// Package h264 makes H.264 with OpenH264, the library of Cisco (BSD licence), as Debian builds it: libopenh264.so.8. This program is not
// linked with it and has no C in it: it opens the library when it needs it.
//
// The structures below are those of version 2.6 (codec/api/wels/codec_app_def.h), field by field. A library of another version is not
// used: its structures could be others.
package h264

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Library is the file that Open takes.
const Library = "libopenh264.so.8"

const major, minor = 2, 6

type library struct{ create, destroy uintptr }

func open(file string) (l library, err error) {
	handle, err := purego.Dlopen(file, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return l, err
	}
	var version uintptr
	for name, to := range map[string]*uintptr{"WelsGetCodecVersionEx": &version, "WelsCreateSVCEncoder": &l.create, "WelsDestroySVCEncoder": &l.destroy} {
		if *to, err = purego.Dlsym(handle, name); err != nil {
			return l, err
		}
	}
	is := new([4]uint32)
	purego.SyscallN(version, uintptr(unsafe.Pointer(is)))
	if is[0] != major || is[1] != minor {
		return l, fmt.Errorf("%s is version %d.%d, and this program knows %d.%d", file, is[0], is[1], major, minor)
	}
	return l, nil
}

// The parameters of the encoder: SEncParamExt.
type params struct {
	usage          int32
	width, height  int32
	bitrate        int32
	control        int32
	rate           float32
	temporalLayers int32
	spatialLayers  int32
	layers         [4]layer

	complexity     int32
	intraPeriod    uint32
	references     int32
	idStrategy     int32
	prefixNAL      bool
	ssei           bool
	simulcast      bool
	padding        int32
	entropy        int32
	skip           bool
	mostBitrate    int32
	mostQP         int32
	leastQP        int32
	mostNAL        uint32
	longTerm       bool
	longTerms      int32
	longTermPeriod uint32
	threads        uint16
	balance        bool
	noLoopFilter   int32
	alpha, beta    int32
	denoise        bool
	background     bool
	adaptiveQuant  bool
	cropping       bool
	sceneChange    bool
	lossless       bool
	fixOvershoot   bool
	idrRatio       int32
	psnr           [3]bool
}

// SSpatialLayerConfig. There is one.
type layer struct {
	width, height        int32
	rate                 float32
	bitrate, mostBitrate int32
	profile, level       int32
	qp                   int32

	sliceMode, slices uint32
	sliceMBs          [35]uint32
	sliceSize         uint32

	signal        bool
	format        uint8
	fullRange     bool
	colours       bool
	primaries     uint8
	transfer      uint8
	matrix        uint8
	aspect        bool
	aspectRatio   int32
	aspectW, aspH uint16
}

// SSourcePicture.
type source struct {
	format        int32
	stride        [4]int32
	data          [4]*byte
	width, height int32
	millis        int64
	psnr          [3]bool
}

// SFrameBSInfo.
type output struct {
	layers int32
	layer  [128]struct {
		temporal, spatial, quality uint8
		frame                      int32
		kind                       uint8
		subSequence                int32
		count                      int32
		lengths                    *int32
		data                       *byte
		psnr                       [3]float32
	}
	frame  int32
	size   int32
	millis int64
}

const (
	cameraRealTime = 0
	bitrateMode    = 1
	lowComplexity  = 0
	baseline       = 66
	i420           = 23
	bt709          = 1
	unknownFormat  = 5

	optionFPS     = 4
	optionBitrate = 5
	optionTrace   = 25
	allLayers     = 4
	onlyErrors    = 1

	frameIDR = 1
)

// The methods of ISVCEncoder, in their order.
const (
	_ = iota // Initialize
	initializeExt
	getDefaultParams
	uninitialize
	encodeFrame
	_ // EncodeParameterSets
	forceIntraFrame
	setOption
	methods
)

// Encoder makes one stream: Constrained Baseline, no B-frames, one slice, each key frame with its parameter sets in front.
type Encoder struct {
	library
	self  unsafe.Pointer
	ready bool
	codec string
	out   *output
}

// most is the highest rate that Rate will be asked for, in kbit/s.
const most = 20_000

// Open makes an encoder with the library in a file.
func Open(file string, width, height, fps, kbps int) (*Encoder, error) {
	l, err := open(file)
	if err != nil {
		return nil, err
	}
	e := &Encoder{library: l, out: new(output)}
	if code, _, _ := purego.SyscallN(l.create, uintptr(unsafe.Pointer(&e.self))); code != 0 || e.self == nil {
		return nil, fmt.Errorf("the encoder does not begin: %d", int32(code))
	}
	p := new(params)
	if err := e.call(getDefaultParams, "its parameters", uintptr(unsafe.Pointer(p))); err != nil {
		e.Close()
		return nil, err
	}
	p.usage, p.control, p.complexity = cameraRealTime, bitrateMode, lowComplexity
	p.width, p.height, p.rate = int32(width), int32(height), float32(fps)
	p.bitrate, p.mostBitrate = bits(kbps), bits(most)
	p.temporalLayers, p.spatialLayers, p.references, p.threads = 1, 1, 1, 1
	p.intraPeriod = 0 // a key frame when somebody asks for one, and at no other time
	p.sceneChange = false
	p.idStrategy = 0
	p.skip = true // it leaves a picture out rather than going over the rate
	// While much moves on a slow line many blurred pictures are better than a few sharp ones: it gets sharp again as soon as it stands.
	p.leastQP, p.mostQP = 12, 48
	p.background, p.adaptiveQuant = false, false // for a camera, not for a glass
	one := &p.layers[0]
	one.width, one.height, one.rate, one.bitrate, one.mostBitrate = p.width, p.height, p.rate, p.bitrate, p.mostBitrate
	one.profile, one.level = baseline, 0
	one.sliceMode, one.slices = 0, 1
	one.signal, one.format, one.fullRange, one.colours = true, unknownFormat, false, true
	one.primaries, one.transfer, one.matrix = bt709, bt709, bt709
	// Else it says each time that it has left pictures out, in the log of the order.
	level := new(int32(onlyErrors))
	if err := e.call(setOption, "how much it says", optionTrace, uintptr(unsafe.Pointer(level))); err != nil {
		e.Close()
		return nil, err
	}
	if err := e.call(initializeExt, "these parameters", uintptr(unsafe.Pointer(p))); err != nil {
		e.Close()
		return nil, err
	}
	e.ready = true
	return e, nil
}

func bits(kbps int) int32 { return int32(min(kbps, math.MaxInt32/1000)) * 1000 }

//go:uintptrescapes
func (e *Encoder) call(method int, what string, args ...uintptr) error {
	table := *(**[methods]uintptr)(e.self)
	code, _, _ := purego.SyscallN(table[method], append([]uintptr{uintptr(e.self)}, args...)...)
	if int32(code) != 0 {
		return fmt.Errorf("the encoder does not take %s: %d", what, int32(code))
	}
	return nil
}

// Rate changes how many pictures a second come at the most, 30 or fewer, and what all of them may have, from the next one on.
func (e *Encoder) Rate(fps, kbps int) error {
	often := new(float32(fps))
	if err := e.call(setOption, "this many pictures", optionFPS, uintptr(unsafe.Pointer(often))); err != nil {
		return err
	}
	to := &struct{ layer, bits int32 }{allLayers, bits(kbps)}
	return e.call(setOption, "this rate", optionBitrate, uintptr(unsafe.Pointer(to)))
}

// Encode gives an access unit in Annex B. Without data the encoder has left the picture out, so that the rate holds.
func (e *Encoder) Encode(picture *image.YCbCr, key bool, at time.Duration) (data []byte, isKey bool, err error) {
	if key {
		if err := e.call(forceIntraFrame, "a key frame", 1, uintptr(math.MaxUint64)); err != nil { // -1: each layer
			return nil, false, err
		}
	}
	in := &source{format: i420, stride: [4]int32{int32(picture.YStride), int32(picture.CStride), int32(picture.CStride)},
		data:  [4]*byte{&picture.Y[0], &picture.Cb[0], &picture.Cr[0]},
		width: int32(picture.Rect.Dx()), height: int32(picture.Rect.Dy()), millis: at.Milliseconds()}
	if err := e.call(encodeFrame, "a picture", uintptr(unsafe.Pointer(in)), uintptr(unsafe.Pointer(e.out))); err != nil {
		return nil, false, err
	}
	runtime.KeepAlive(picture)
	if e.out.size <= 0 {
		return nil, false, nil
	}
	data = make([]byte, 0, e.out.size)
	for _, l := range e.out.layer[:e.out.layers] {
		n := 0
		for _, length := range unsafe.Slice(l.lengths, l.count) {
			n += int(length)
		}
		data = append(data, unsafe.Slice(l.data, n)...)
	}
	isKey = e.out.frame == frameIDR
	if isKey {
		if e.codec = codec(data); e.codec == "" {
			return nil, false, errors.New("a key frame without its parameter sets")
		}
	}
	return data, isKey, nil
}

// Codec is the name of what comes out, for a browser. It is there from the first key frame on.
func (e *Encoder) Codec() string { return e.codec }

// Close gives the memory back.
func (e *Encoder) Close() {
	if e.self == nil {
		return
	}
	if e.ready {
		_ = e.call(uninitialize, "its end")
	}
	purego.SyscallN(e.destroy, uintptr(e.self))
	e.self = nil
}

// codec reads the name from the first parameter set.
func codec(data []byte) string {
	const sps = 7
	for i := 0; i+7 < len(data); i++ {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 && data[i+3]&0x1f == sps {
			return fmt.Sprintf("avc1.%02x%02x%02x", data[i+4], data[i+5], data[i+6])
		}
	}
	return ""
}
