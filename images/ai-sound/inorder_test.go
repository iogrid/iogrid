package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func box(name string, in ...[]byte) []byte {
	all := bytes.Join(in, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(all)+8)), name...), all...)
}

func read(t *testing.T, sound []byte) string {
	t.Helper()
	all, err := io.ReadAll(inOrder(bytes.Clone(sound)))
	if err != nil {
		t.Fatal(err)
	}
	return string(all)
}

func TestTheListComesFirst(t *testing.T) {
	// The places of two parts of the sound, and of one that is behind the list.
	list := func(places ...uint32) []byte {
		stco, co64 := binary.BigEndian.AppendUint32(make([]byte, 4), uint32(len(places))), binary.BigEndian.AppendUint32(make([]byte, 4), uint32(len(places)))
		for _, p := range places {
			stco, co64 = binary.BigEndian.AppendUint32(stco, p), binary.BigEndian.AppendUint64(co64, uint64(p))
		}
		track := func(places []byte) []byte { return box("trak", box("mdia", box("minf", box("stbl", places)))) }
		return box("moov", box("mvhd", make([]byte, 20)), track(box("stco", stco)), track(box("co64", co64)))
	}
	head, sound, more := box("ftyp", []byte("M4A ")), box("mdat", []byte("the sound of a phone")), box("mdat", []byte("more"))
	at, by := uint32(len(head)+8), uint32(len(list(0, 0, 0)))
	behind := uint32(len(head)+len(sound)) + by + 8
	phone := bytes.Join([][]byte{head, sound, list(at, at+4, behind), more}, nil)
	want := string(bytes.Join([][]byte{head, list(at+by, at+4+by, behind), sound, more}, nil))
	if got := read(t, phone); got != want {
		t.Errorf("a recording of a phone:\n%q\nwant\n%q", got, want)
	}

	chunk := func(name, in string) string {
		return name + string(binary.BigEndian.AppendUint64(nil, uint64(len(in)))) + in
	}
	small := func(name, in string) string {
		return name + string(binary.BigEndian.AppendUint32(nil, uint32(len(in)))) + in + strings.Repeat("\x00", len(in)%2)
	}
	apple := "caff\x00\x01\x00\x00" + chunk("desc", "what")
	old := "FORM\x00\x00\x00\x40AIFF"
	for name, c := range map[string][2]string{
		"caf":               {apple + chunk("data", "sound") + chunk("pakt", "list"), apple + chunk("pakt", "list") + chunk("data", "sound")},
		"aiff":              {old + small("SSND", "odd") + small("COMM", "list"), old + small("COMM", "list") + small("SSND", "odd")},
		"caf in order":      {apple + chunk("data", "sound"), ""},
		"caf without end":   {apple + "data\xff\xff\xff\xff\xff\xff\xff\xffsound", ""},
		"caf broken":        {apple + chunk("data", "sound") + "pakt", ""},
		"aiff in order":     {old + small("COMM", "list") + small("SSND", "odd"), ""},
		"mp4 in order":      {string(want), ""},
		"mp4 without list":  {string(append(bytes.Clone(head), sound...)), ""},
		"mp4 broken":        {string(phone[:len(phone)-len(more)-1]), ""},
		"mp4 of nothing":    {"\x00\x00\x00\x00mdat", ""},
		"mp4 longer":        {"\x00\x00\x00\x01mdat\xff\xff\xff\xff\xff\xff\xff\xff" + string(list(1)), ""},
		"mp4 with a hole":   {string(box("mdat", nil)) + string(box("moov", box("trak", box("mdia", box("minf", box("stbl", box("stco", []byte{0, 0, 0, 0, 255, 255, 255, 255, 1}))))))), "-"},
		"something else":    {"hello", ""},
		"nothing":           {"", ""},
		"only the word caf": {"caff", ""},
	} {
		if c[1] == "" {
			c[1] = c[0]
		}
		if got := read(t, []byte(c[0])); got != c[1] && c[1] != "-" {
			t.Errorf("%s: %q, want %q", name, got, c[1])
		}
	}
}

// ffmpeg reads each form through the pipe as it reads it from a file. It needs an ffmpeg that can also write them:
// where there is none this is skipped. FFMPEG_OF_THE_PACK may be the one of images/ai-mac, which only reads.
func TestEveryFormThroughAPipe(t *testing.T) {
	writes, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("there is no ffmpeg here")
	}
	reads := writes
	if own := os.Getenv("FFMPEG_OF_THE_PACK"); own != "" {
		reads = own
	}
	ear := &transcriber{options: options{ffmpeg: reads, longest: time.Minute, scratch: "/nowhere"}}
	dir := t.TempDir()
	const video = "-f lavfi -i testsrc=d=5:s=64x64:r=5 -map 1:v -map 0:a -c:v mpeg4 "
	forms := map[string]string{
		"phone.m4a": "-c:a aac", "phone.mov": "-c:a alac", "film.mp4": video + "-c:a aac", "first.m4a": "-c:a aac -movflags faststart",
		"browser.mp4": "-c:a aac -movflags frag_keyframe+empty_moov", "browser.webm": "-ar 48000 -c:a opus -strict -2", "x.mkv": "-c:a flac",
		"x.ogg": "-c:a vorbis -strict -2 -ac 2", "x.oga": "-ar 48000 -c:a opus -strict -2 -f ogg", "x.flac": "-c:a flac", "x.aac": "-c:a aac",
		"plain.caf": "-c:a pcm_s16be", "lossless.caf": "-c:a alac", "x.aiff": "-c:a pcm_s16be",
		"x.wav": "-c:a pcm_s16le", "wide.wav": "-ar 44100 -ac 2 -c:a pcm_s24le", "x.mpg": "-c:a mp2 -f mpeg", "x.ts": "-c:a mp2 -f mpegts", "x.mp3": "-c:a mp2 -f mp2",
	}
	last := 0
	for name, how := range forms {
		file := filepath.Join(dir, name)
		args := []string{"-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=440:d=5:r=48000"}
		if out, err := exec.Command(writes, append(append(args, strings.Fields(how)...), file)...).CombinedOutput(); err != nil {
			t.Errorf("%s cannot be written: %v %s", name, err, out)
			continue
		}
		sound, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		want, err := exec.Command(reads, "-nostdin", "-v", "quiet", "-i", "file:"+file, "-map", "0:a:0", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1").Output()
		if err != nil || len(want) < 4*perSec {
			t.Errorf("%s cannot be read from a file: %v, %d bytes", name, err, len(want))
			continue
		}
		if parts := inOrder(bytes.Clone(sound)); parts != nil {
			if _, moved := parts.(*bytes.Reader); !moved {
				last++
			}
		}
		if got, err := ear.plain(t.Context(), sound); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s through a pipe: %d bytes and %v, from a file %d", name, len(got), err, len(want))
		}
	}
	if last < 4 {
		t.Errorf("only %d of the forms had their list at the end: that is what this is about", last)
	}
}
