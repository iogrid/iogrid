package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This test program is also the two programs behind, and ffmpeg where there is none.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "pretend-whisper":
			pretendWhisper(os.Args[2])
			return
		case "pretend-speaker":
			pretendSpeaker(os.Args[2])
			return
		case "pretend-piper":
			pretendPiper()
			return
		case "pretend-keeper":
			pretendKeeper()
			return
		case "ai-sound":
			os.Args = os.Args[1:]
			main()
			return
		}
	}
	if strings.HasSuffix(os.Args[0], "ffmpeg") {
		pretendFfmpeg()
		return
	}
	os.Exit(m.Run())
}

// pretendKeeper starts ai-sound as the keeper of iogridd does, says its number, and never ends it.
func pretendKeeper() {
	cmd := exec.Command(os.Args[0], append([]string{"ai-sound"}, os.Args[2:]...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	fmt.Println(cmd.Process.Pid)
	_ = cmd.Wait()
}

// pretendWhisper says how long the sound is and what stands in the fields, in the form of whisper-server.
func pretendWhisper(port string) {
	http.HandleFunc("/health", func(http.ResponseWriter, *http.Request) {})
	http.HandleFunc("/inference", func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wav, _ := io.ReadAll(file)
		if r.FormValue("prompt") == "end" {
			os.Exit(3)
		}
		if r.FormValue("prompt") == "wait" {
			<-r.Context().Done()
			return
		}
		if r.FormValue("language") == "xx" {
			w.WriteHeader(http.StatusUnprocessableEntity) // transcribe-server alone says this
			return
		}
		_, _ = fmt.Fprintf(w, `{"language":%q,"duration":9,"text":"no","segments":[
			{"id":0,"start":0,"end":1.5,"text":" It is %d","avg_logprob":-0.1,"words":[{"word":" It","start":0,"end":0.5},{"word":" is","start":0.5,"end":0.7},{"word":" %d","start":0.7,"end":1.5}]},
			{"id":1,"start":1.5,"end":3,"text":" waterfall, 水火","words":[{"word":" water","start":1.5,"end":2},{"word":"fall","start":2,"end":2.5},{"word":",","start":2.5,"end":2.5},{"word":" 水","start":2.5,"end":2.7},{"word":"火","start":2.7,"end":3}]}]}`,
			r.FormValue("language")+r.FormValue("audio_ctx"), len(wav)-44, len(wav)-44)
	})
	serve(port)
}

func serve(port string) {
	network, address := "tcp", "127.0.0.1:"+port
	if strings.HasSuffix(port, ".sock") {
		network, address = "unix", port
	}
	l, err := net.Listen(network, address)
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.Serve(l, nil)) //nolint:gosec // it is a test
}

// pretendSpeaker speaks as audio.cpp does: a loud second at once, and another one after the call /more. For "Pause" there
// is a second and a half of silence between them, for "Fade" there is only the silence. Any field that it does not know
// is an error.
func pretendSpeaker(port string) {
	more := make(chan bool)
	http.HandleFunc("/health", func(http.ResponseWriter, *http.Request) {})
	http.HandleFunc("/more", func(http.ResponseWriter, *http.Request) { more <- true })
	http.HandleFunc("/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Model   string `json:"model"`
			Input   string `json:"input"`
			Form    string `json:"response_format"`
			Stream  string `json:"stream_format"`
			Options struct {
				File string `json:"voice_file"`
			} `json:"options"`
		}
		in := json.NewDecoder(r.Body)
		in.DisallowUnknownFields()
		if in.Decode(&q) != nil || q.Model != "voice" || q.Form != "pcm" || q.Stream != "sse" || !strings.HasSuffix(q.Options.File, ".npy") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		event := func(v string) {
			_, _ = fmt.Fprintf(w, "event: x\ndata: %s\n\n", v)
			_ = http.NewResponseController(w).Flush()
		}
		second := `{"type":"speech.audio.delta","audio":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x40, 0x1f}, 24000)) + `"}`
		event(second)
		switch {
		case strings.HasPrefix(q.Input, "Wait"):
			<-more
			event(second)
		case strings.HasPrefix(q.Input, "Pause"), strings.HasPrefix(q.Input, "Fade"):
			event(`{"type":"speech.audio.delta","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 3*24000)) + `"}`)
			if q.Input[0] == 'P' {
				event(second)
			}
		case strings.HasPrefix(q.Input, "Fail"):
			event(`{"type":"error","error":{"message":"Fail"}}`)
			return
		case strings.HasPrefix(q.Input, "Break"):
			return
		}
		event(`{"type":"speech.audio.done"}`)
		event(`[DONE]`)
	})
	serve(port)
}

// pretendPiper speaks a tenth of a second for each letter.
func pretendPiper() {
	lines := json.NewDecoder(os.Stdin)
	for {
		var line struct {
			Text string `json:"text"`
			File string `json:"output_file"`
		}
		if lines.Decode(&line) != nil {
			return
		}
		if strings.Contains(line.Text, "end now") {
			os.Exit(3)
		}
		sound := tone(22050, float64(len(line.Text))/10)
		_ = os.WriteFile(line.File, append(wavHead(22050, len(sound)), sound...), 0o600)
		fmt.Println(line.File)
	}
}

// pretendFfmpeg passes on a plain sound as it is. The sound of a customer is a WAV, and that of a voice has no head.
func pretendFfmpeg() {
	if slices.Contains(os.Args, "-format_whitelist") {
		head := make([]byte, 44)
		if _, err := io.ReadFull(os.Stdin, head); err != nil || !bytes.HasPrefix(head, []byte("RIFF")) {
			os.Exit(1)
		}
	}
	_, _ = io.Copy(os.Stdout, os.Stdin)
}

func tone(rate int, seconds float64) []byte {
	var b []byte
	for i := range int(float64(rate) * seconds) {
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(8000*math.Sin(float64(i)*2*math.Pi*220/float64(rate)))))
	}
	return b
}

func pretended(t *testing.T) options {
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ffmpeg := t.TempDir() + "/ffmpeg"
	if err := os.Symlink(me, ffmpeg); err != nil {
		t.Fatal(err)
	}
	if real, err := exec.LookPath("ffmpeg"); err == nil {
		ffmpeg = real
	}
	return options{atOnce: 2, scratch: t.TempDir(), ffmpeg: ffmpeg, longest: time.Minute, timeout: time.Minute, engine: []string{me}}
}

func opened(t *testing.T, start func(context.Context, options) (engine, error), o options) (string, engine) {
	e, err := start(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(withHealth(e))
	t.Cleanup(s.Close)
	return s.URL, e
}

// asForm is the body of a call, and its type.
func asForm(sound []byte, fields ...string) (io.Reader, string) {
	var b bytes.Buffer
	f := multipart.NewWriter(&b)
	for i := 0; i < len(fields); i += 2 {
		_ = f.WriteField(fields[i], fields[i+1])
	}
	part, _ := f.CreateFormFile("file", "sound")
	_, _ = part.Write(sound)
	_ = f.Close()
	return &b, f.FormDataContentType()
}

func hear(t *testing.T, url string, sound []byte, fields ...string) (int, string) {
	t.Helper()
	form, kind := asForm(sound, fields...)
	resp, err := http.Post(url+"/v1/audio/transcriptions", kind, form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestTranscribe(t *testing.T) {
	o := pretended(t)
	o.engine = append(o.engine, "pretend-whisper", "{port}")
	url, e := opened(t, startTranscribe, o)
	sound := tone(16000, 2)
	status, body := hear(t, url, append(wavHead(16000, len(sound)), sound...), "language", "en")
	var got answer
	if err := json.Unmarshal([]byte(body), &got); err != nil || status != http.StatusOK {
		t.Fatalf("%d %s", status, body)
	}
	if got.Text != "It is 64000 waterfall, 水火" || got.Duration != 2 || got.Language != "en" || len(got.Segments) != 2 || got.Segments[0].AvgLogprob != -0.1 {
		t.Errorf("%+v", got)
	}
	want := []word{{"It", 0, 0.5}, {"is", 0.5, 0.7}, {"64000", 0.7, 1.5}, {"waterfall,", 1.5, 2.5}, {"水", 2.5, 2.7}, {"火", 2.7, 3}}
	if !reflect.DeepEqual(got.Words, want) {
		t.Errorf("the words are %+v", got.Words)
	}
	for name, wrong := range map[string]string{"no sound": "hello", "a list of other files": "#EXTM3U\n#EXTINF:1,\nfile:///etc/hostname\n", "nothing": ""} {
		if status, body := hear(t, url, []byte(wrong)); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	whole := append(wavHead(16000, len(sound)), sound...)
	for _, f := range [][2]string{{"language", "en -m /etc/passwd"}, {"language", ""}, {"temperature", "NaN"}, {"temperature", "2"},
		{"temperature", "x"}, {"prompt", strings.Repeat("a", maxPrompt+1)}, {"prompt", "\xff"}} {
		if status, body := hear(t, url, whole, f[0], f[1]); status != http.StatusBadRequest {
			t.Errorf("%s %.20q: %d %s", f[0], f[1], status, body)
		}
	}
	if status, body := hear(t, url, whole, "language", "xx"); status != http.StatusBadRequest || !strings.Contains(body, "does not know the language") {
		t.Errorf("a language that the model does not know: %d %s", status, body)
	}
	// What a customer adds never reaches whisper: its answer has the window at the end of the language.
	if _, body := hear(t, url, whole, "language", "en", "audio_ctx", "1", "model", "/etc/passwd"); !strings.Contains(body, `"language":"en"`) {
		t.Errorf("a field of a customer has gone through: %s", body)
	}
	for _, path := range []string{"/load", "/inference", "/"} {
		if resp, err := http.Post(url+path, "text/plain", nil); err != nil || resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %v, %v", path, resp, err)
		} else {
			_ = resp.Body.Close()
		}
	}
	for seconds, want := range map[int]int{60: http.StatusOK, 61: http.StatusBadRequest} {
		long := make([]byte, seconds*perSec)
		status, body := hear(t, url, append(wavHead(16000, len(long)), long...))
		if status != want || (want != http.StatusOK && !strings.Contains(body, `"A sound may be 1 minutes long. Please send it in parts."`)) { // iogridd reads its beginning
			t.Errorf("%d seconds of 60: %d %s", seconds, status, body)
		}
	}

	// Too slow is no fault of the program, and the next call goes on.
	hurried := o
	hurried.timeout = 2 * time.Second
	inTime, _ := opened(t, startTranscribe, hurried)
	if status, body := hear(t, inTime, whole, "prompt", "wait"); status != http.StatusGatewayTimeout || !strings.Contains(body, "It took too long.") {
		t.Errorf("a call without an end: %d %s", status, body)
	}
	if status, body := hear(t, inTime, whole); status != http.StatusOK {
		t.Errorf("the next one: %d %s", status, body)
	}

	if status, _ := hear(t, url, append(wavHead(16000, len(sound)), sound...), "prompt", "end"); status != http.StatusInternalServerError {
		t.Errorf("a whisper that ends: %d", status)
	}
	select {
	case <-e.Failed():
	case <-time.After(10 * time.Second):
		t.Error("nobody hears that whisper has ended")
	}
}

func speak(t *testing.T, url, body string) (int, []byte, error) {
	t.Helper()
	resp, err := http.Post(url+"/v1/audio/speech", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sound, err := io.ReadAll(resp.Body)
	return resp.StatusCode, sound, err
}

// The keeper of a Mac allows no byte in a file, to none of its programs. A call is answered all the same, and an
// engine that tries to write lives on.
func TestNothingIsWrittenIntoAFile(t *testing.T) {
	scratch, me := t.TempDir(), pretended(t)
	socket, engine := filepath.Join(scratch, "ai.sock"), `echo a word > "$1/left"; shift; exec "$@"`
	ai := exec.CommandContext(t.Context(), "/bin/sh", "-c", `ulimit -f 0 && exec "$@"`, "sh", os.Args[0], "ai-sound", "transcribe", "-listen", "unix:"+socket,
		"-at-once", "1", "-scratch", scratch, "-ffmpeg", me.ffmpeg, "--", "/bin/sh", "-c", engine, "sh", scratch, os.Args[0], "pretend-whisper", "{socket}")
	if err := ai.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- ai.Wait() }()
	defer func() { _ = ai.Process.Signal(syscall.SIGTERM); <-ended }()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}, Timeout: 20 * time.Second}
	for began := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := client.Get("http://ai/health"); err == nil {
			_ = resp.Body.Close()
			break
		} else if time.Since(began) > 20*time.Second {
			t.Fatal(err)
		}
	}
	sound := tone(16000, 1)
	form, kind := asForm(append(wavHead(16000, len(sound)), sound...))
	resp, err := client.Post("http://ai/v1/audio/transcriptions", kind, form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "waterfall") {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
	if left, err := os.ReadFile(filepath.Join(scratch, "left")); err != nil || len(left) > 0 {
		t.Errorf("the engine has not tried, or could write: %q, %v", left, err)
	}
}

// The keeper was killed before ai-sound could look who its parent is.
func TestItEndsWithoutItsKeeper(t *testing.T) {
	scratch := t.TempDir()
	late := exec.Command(os.Args[0], "ai-sound", "transcribe", "-listen", "unix:"+filepath.Join(scratch, "ai.sock"),
		"-scratch", scratch, "--", os.Args[0], "pretend-whisper", "{port}")
	late.Env = append(os.Environ(), "IOGRID_KEEPER=1")
	late.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := late.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- late.Wait() }()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-late.Process.Pid, syscall.SIGKILL)
		t.Error("it lives on")
	}
}

// The keeper is killed and can end nobody any more.
func TestItEndsWithItsParent(t *testing.T) {
	scratch := t.TempDir()
	keeper := exec.Command(os.Args[0], "pretend-keeper", "transcribe", "-listen", "unix:"+filepath.Join(scratch, "ai.sock"),
		"-scratch", scratch, "--", os.Args[0], "pretend-whisper", "{port}")
	out, err := keeper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	says, err := keeper.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	var group int
	if _, err := fmt.Fscan(out, &group); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-group, syscall.SIGKILL) }()
	var ready string
	if _, err := fmt.Fscan(says, &ready); err != nil || ready != "ready" {
		t.Fatalf("%q, %v", ready, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := syscall.Kill(-group, 0); err != nil {
		t.Fatalf("it has ended with its keeper still there: %v", err)
	}
	_ = keeper.Process.Kill()
	for began := time.Now(); syscall.Kill(-group, 0) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Since(began) > 10*time.Second {
			t.Fatal("ai-sound or its engine lives on")
		}
	}
	_ = keeper.Wait()
}

// On a Mac nothing of it has a port, and the first call is our own.
func TestTranscribeOnAFile(t *testing.T) {
	o := pretended(t)
	o.engine = append(o.engine, "pretend-whisper", "{socket}")
	o.atOnce, o.fit, o.warm = 1, true, filepath.Join(t.TempDir(), "warm.wav")
	sound := append(tone(16000, 1), make([]byte, perSec/2)...)
	if err := os.WriteFile(o.warm, append(wavHead(16000, len(sound)), sound...), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := startTranscribe(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(o.scratch, "engine-0.sock")); err != nil {
		t.Error(err)
	}
	a, err := e.(*transcriber).hear(t.Context(), <-e.(*transcriber).free, &asked{language: "en"}, sound)
	if err != nil || a.Language != "en750" {
		t.Errorf("%+v, %v", a, err)
	}
	o.warm = "/nowhere"
	if _, err := startTranscribe(t.Context(), o); err == nil {
		t.Error("it is ready without its first sound")
	}
}

func TestWindow(t *testing.T) {
	quiet, loud := make([]byte, perSec/2), tone(16000, 0.5)
	for _, c := range []struct {
		seconds float64
		end     []byte
		want    int
	}{{1, quiet, 750}, {14, quiet, 850}, {20.5, quiet, 1200}, {26, quiet, 1450}, {27, quiet, 0}, {60, quiet, 0}, {14, loud, 0}} {
		if got := window(append(tone(16000, c.seconds), c.end...)); got != c.want {
			t.Errorf("%g s: %d, not %d", c.seconds, got, c.want)
		}
	}
	if window(nil) != 750 {
		t.Error("nothing is a short sound")
	}
}

func TestSpeak(t *testing.T) {
	o := pretended(t)
	o.engine, o.voices = append(o.engine, "pretend-piper"), map[string]string{"a": "a.onnx", "b": "b.onnx"}
	url, e := opened(t, startSpeak, o)
	status, sound, err := speak(t, url, `{"input":"This is the first sentence. And this is the second one.","voice":"b","response_format":"wav"}`)
	if want := 2 * 22050 * 54 / 10; err != nil || status != http.StatusOK || len(sound) < want-4096 || len(sound) > want+4096 {
		t.Errorf("%d, %d bytes, %v; want about %d", status, len(sound), err, want)
	}
	for _, wrong := range []string{`x`, `{"input":" ","voice":"a"}`, `{"input":"x","voice":"c"}`, `{"input":"x","voice":"a","response_format":"exe"}`, `{"input":"x","voice":"a","speed":9}`} {
		if status, _, _ := speak(t, url, wrong); status != http.StatusBadRequest {
			t.Errorf("%s: %d", wrong, status)
		}
	}
	if status, _, err := speak(t, url, `{"input":"This is the first sentence. And now you end now.","voice":"a","response_format":"wav"}`); status == http.StatusOK && err == nil {
		t.Error("half a sound is taken for a whole one")
	}
	select {
	case <-e.Failed():
	case <-time.After(10 * time.Second):
		t.Error("nobody hears that piper has ended")
	}
}

// A server behind gives its sound while it makes it, and a customer hears it then.
func TestSpeakWhileItIsMade(t *testing.T) {
	o := pretended(t)
	o.engine, o.voices = append(o.engine, "pretend-speaker", "{socket}"), map[string]string{"a": "/a.npy", "b": "/b.npy"}
	o.atOnce, o.voiceAs, o.rate = 1, "voice_file", 24000
	url, e := opened(t, startSpeak, o)
	resp, err := http.Post(url+"/v1/audio/speech", "application/json", strings.NewReader(`{"input":"Wait for\nme.","voice":"b","response_format":"wav","options":{"voice_file":"/etc/passwd.npy"}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Nearly all of the first second is here while the engine still waits.
	first := make([]byte, 40000)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatal(err)
	}
	all := e.(*speaker).free["a"]
	select {
	case <-all:
		t.Error("the other voice is free, and there is one engine")
	default:
	}
	server := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(o.scratch, "engine-0.sock"))
	}}}
	if _, err := server.Get("http://engine/more"); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(resp.Body)
	// Every sample that the engine made, and then its last one goes to silence.
	said, end := bytes.Repeat([]byte{0x40, 0x1f}, 2*24000), tail(24000, 8000)
	if whole := append(first, rest...); err != nil || !bytes.HasSuffix(whole, append(said, end...)) || len(whole) > len(said)+len(end)+4096 {
		t.Errorf("%d bytes, %v", len(whole), err)
	}
	loud := bytes.Repeat([]byte{0x40, 0x1f}, 24000)
	if _, sound, err := speak(t, url, `{"input":"Pause for a second and a half.","voice":"a","response_format":"wav"}`); err != nil || !bytes.HasSuffix(sound, slices.Concat(loud, make([]byte, 24000), loud, end)) {
		t.Errorf("a long pause: %d bytes, %v", len(sound), err)
	}
	if _, sound, err := speak(t, url, `{"input":"Fade away.","voice":"a","response_format":"wav"}`); err != nil || !bytes.HasSuffix(sound, append(loud, make([]byte, 2*24000*275/1000)...)) {
		t.Errorf("a long silence at the end: %d bytes, %v", len(sound), err)
	}
	for _, text := range []string{"Fail please.", "Break off."} {
		if status, _, err := speak(t, url, `{"input":"`+text+`","voice":"a","response_format":"wav"}`); status == http.StatusOK && err == nil {
			t.Errorf("%s: half a sound is taken for a whole one", text)
		}
	}
	if status, _, err := speak(t, url, `{"input":"And again.","voice":"a","response_format":"wav"}`); status != http.StatusOK || err != nil {
		t.Errorf("after a failure: %d, %v", status, err)
	}
	o.voices["c"] = "/c.exe"
	if _, err := startSpeak(t.Context(), o); err == nil {
		t.Error("it is ready with a voice that does not speak")
	}
}

// Louder by the same factor from its first sample to its last, never above the ceiling, and not one sample more or less.
func TestLouder(t *testing.T) {
	const rate, decibels = 44100, 13
	// Quiet words, one that is much too loud when it is raised, and quiet ones again.
	var said []byte
	for i := range rate {
		high := 1500.0
		if i > rate/3 && i < rate/2 {
			high = 20000
		}
		said = binary.LittleEndian.AppendUint16(said, uint16(int16(high*math.Sin(float64(i)*2*math.Pi*220/rate))))
	}
	at := func(sound []byte, i int) float64 { return float64(int16(binary.LittleEndian.Uint16(sound[2*i:]))) }
	whole := newLouder(rate, decibels)
	first := whole.hear(said)
	if late := (len(said) - len(first)) / 2; late > rate/200 {
		t.Errorf("%d samples are held back", late)
	}
	loud := append(first, whole.rest()...)
	if len(loud) != len(said) {
		t.Fatalf("%d bytes came out of %d", len(loud), len(said))
	}
	factor, high := math.Pow(10, decibels/20.0), 0.0
	for i := range len(said) / 2 {
		v, usual := at(loud, i), at(said, i)*factor
		high = max(high, math.Abs(v))
		// The loud word begins after a third of a second and ends after half of one: five milliseconds before it the
		// voice begins to give way, and 0.4 s after it nothing is left of that.
		if far := i < rate/3-rate/200 || i > rate*9/10; far && math.Abs(v-usual) > 2 || math.Abs(v) > math.Abs(usual)+1 || v*usual < 0 {
			t.Fatalf("sample %d is %g, and louder alone it is %g", i, v, usual)
		}
	}
	if high > ceiling*(1<<15)+1 || high < ceiling*(1<<15)*0.97 {
		t.Errorf("the loudest sample is %g, the ceiling %g", high, ceiling*(1<<15))
	}
	// The pieces come as they come, also with half a sample at the end.
	pieces, together := newLouder(rate, decibels), []byte(nil)
	for from, n := 0, 1; from < len(said); from, n = from+n, n*2+1 {
		n = min(n, len(said)-from)
		together = append(together, pieces.hear(said[from:from+n])...)
	}
	if together = append(together, pieces.rest()...); !bytes.Equal(together, loud) {
		t.Error("in pieces it is another sound")
	}
	// A voice that nobody makes louder is given on byte for byte.
	if same := newLouder(rate, 0); !bytes.Equal(append(same.hear(said[:7]), same.rest()...), said[:7]) {
		t.Error("another voice is changed too")
	}
}

// Louder in the stream too: the customer hears the beginning while the engine still speaks, and the end is not lost.
func TestSpeakLouderWhileItIsMade(t *testing.T) {
	o := pretended(t)
	o.engine, o.voices = append(o.engine, "pretend-speaker", "{socket}"), map[string]string{"a": "/a.npy", "b": "/b.npy"}
	o.atOnce, o.voiceAs, o.rate, o.louder = 1, "voice_file", 24000, map[string]float64{"b": 6}
	url, _ := opened(t, startSpeak, o)
	resp, err := http.Post(url+"/v1/audio/speech", "application/json", strings.NewReader(`{"input":"Wait for me.","voice":"b","response_format":"wav"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	first := make([]byte, 40000)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatal(err)
	}
	server := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(o.scratch, "engine-0.sock"))
	}}}
	if _, err := server.Get("http://engine/more"); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(resp.Body)
	alone := newLouder(24000, 6)
	want := append(alone.hear(append(bytes.Repeat([]byte{0x40, 0x1f}, 2*24000), tail(24000, 8000)...)), alone.rest()...)
	if whole := append(first, rest...); err != nil || !bytes.HasSuffix(whole, want) || len(whole) > len(want)+4096 {
		t.Errorf("%d bytes, want %d and a head; %v", len(whole), len(want), err)
	}
	// The other voice stays as it is.
	_, sound, err := speak(t, url, `{"input":"And again.","voice":"a","response_format":"wav"}`)
	if want := append(bytes.Repeat([]byte{0x40, 0x1f}, 24000), tail(24000, 8000)...); err != nil || !bytes.HasSuffix(sound, want) {
		t.Errorf("the other voice: %d bytes, %v", len(sound), err)
	}
	o.louder = map[string]float64{"c": 6}
	if _, err := startSpeak(t.Context(), o); err == nil {
		t.Error("it is ready with a louder voice that is not there")
	}
	for by, right := range map[string]bool{"b=13": true, "b=6.5": true, "b": false, "b=": false, "b=x": false, "b=0": false, "b=-3": false, "b=21": false, "b=NaN": false, "b=Inf": false} {
		if err := o.raise(by); (err == nil) != right {
			t.Errorf("-louder %s: %v", by, err)
		}
	}
}

// A long silence becomes a natural one, and every word stays, also a quiet one between two silences.
func TestShorter(t *testing.T) {
	const rate = 44100
	hum := func(seconds, high float64) (b []byte) {
		for i := range int(math.Round(rate * seconds)) {
			b = binary.LittleEndian.AppendUint16(b, uint16(int16(high*math.Sin((float64(i)+0.5)*2*math.Pi*233/rate))))
		}
		return b
	}
	// The silence of a loud voice is as loud as a quiet word of a soft one: only the voice itself tells them apart.
	for _, high := range []float64{16000, 400} {
		word, quietWord, silence := hum(0.5, high), hum(0.2, high/30), func(seconds float64) []byte { return hum(seconds, high/1000) }
		said := slices.Concat(word, silence(1.2), quietWord, silence(1), word, silence(0.6), word, silence(1))
		// words are the samples of a sound that are no silence, silences the lengths of what is between them, in seconds.
		split := func(sound []byte) (words []int16, silences []float64) {
			last, before := 0, 0
			for i := range len(sound)/2 + 1 {
				v := 32767
				if i < len(sound)/2 {
					v = int(int16(binary.LittleEndian.Uint16(sound[2*i:])))
				}
				if float64(max(v, -v)) > high/900 {
					if i-last > rate/50 {
						silences = append(silences, math.Round(float64(i-last)/rate*100)/100)
					}
					words, last = append(words, int16(v)), i
				} else if step := v - before; float64(max(step, -step)) > high/900 && i-last > rate/500 {
					t.Errorf("voice %g: sample %d is a click of %d", high, i, step)
				}
				before = v
			}
			return words, silences
		}
		whole := newShorter(rate)
		// As long as somebody speaks, and in a quarter of a second after it, nothing is held back.
		first := whole.hear(said[:3*rate/2])
		if len(first) != 3*rate/2 {
			t.Errorf("voice %g: %d bytes of the beginning wait", high, 3*rate/2-len(first))
		}
		heard := slices.Concat(first, whole.hear(said[3*rate/2:]), whole.rest())
		wanted, _ := split(said)
		words, silences := split(heard)
		if !slices.Equal(words, wanted) {
			t.Errorf("voice %g: %d samples of the words are left of %d, or they are others", high, len(words), len(wanted))
		}
		if want := []float64{0.5, 0.5, 0.6, 0.28}; !slices.Equal(silences, want) {
			t.Errorf("voice %g: silences of %v seconds, want %v", high, silences, want)
		}
		// The pieces come as they come, also with half a sample at the end.
		pieces, together := newShorter(rate), []byte(nil)
		for from, n := 0, 1; from < len(said); from, n = from+n, n*2+1 {
			n = min(n, len(said)-from)
			together = append(together, pieces.hear(said[from:from+n])...)
		}
		if together = append(together, pieces.rest()...); !bytes.Equal(together, heard) {
			t.Errorf("voice %g: in pieces it is another sound", high)
		}
		// A voice may end in the middle of a piece, and right after a word.
		for _, all := range [][]byte{said[:2*rate/2+2*100], said[:3*rate/2+2*rate/5+2*7]} {
			end := newShorter(rate)
			got := append(end.hear(all), end.rest()...)
			if want := min(len(all), 2*(rate/2+rate*3/10)); len(got) > want || len(got) < want-2*rate/30 {
				t.Errorf("voice %g: %d bytes of %d when it ends there", high, len(got), len(all))
			}
		}
	}
}

// A voice that stops in the middle of a wave: no jump that is heard as a click, and then a quarter of a second of silence.
func TestTail(t *testing.T) {
	for _, last := range []int{32767, -32768, 1000, 0} {
		sound, before := tail(44100, last), last
		if len(sound) != 2*(220+11025) {
			t.Fatalf("%d bytes", len(sound))
		}
		for i := range len(sound) / 2 {
			v := int(int16(binary.LittleEndian.Uint16(sound[2*i:])))
			if step := v - before; max(step, -step) > 150 || max(v, -v) > max(last, -last) || i >= 219 && v != 0 {
				t.Fatalf("after %d, sample %d is %d after %d", last, i, v, before)
			}
			before = v
		}
	}
}

// At the usual speed no filter may hold back the first sound and lose the last one.
func TestTempo(t *testing.T) {
	for speed, want := range map[float64]string{1: "anull", 1.5: "atempo=1.5", 4: "atempo=4", 0.5: "atempo=0.5", 0.25: "atempo=0.5,atempo=0.5"} {
		if got := tempo(speed); got != want {
			t.Errorf("%g: %s, want %s", speed, got, want)
		}
	}
}

func TestSentences(t *testing.T) {
	for text, want := range map[string][]string{
		"Hello.": {"Hello."},
		"The value is 3.5 here, or more. Is it?\nYes":   {"The value is 3.5 here, or more.", "Is it?", "Yes"},
		"Dr. Who is a man of time and space.  Next one": {"Dr. Who is a man of time and space.", "Next one"},
		" \n ... ": nil,
		// No breath where the sentence goes on.
		"I have asked our good friend Dr. Smith for it. He is in.": {"I have asked our good friend Dr. Smith for it.", "He is in."},
		"There are other ways to do it, e.g. The Hague way. So?":   {"There are other ways to do it, e.g. The Hague way.", "So?"},
		"It was written by the good J. R. Miller from The Hague.":  {"It was written by the good J. R. Miller from The Hague."},
		"We have pears, apples, nuts etc. on the table. And tea.":  {"We have pears, apples, nuts etc. on the table.", "And tea."},
		"Agent 7 built version 0.1.16 at 15:13. It costs $3.75.":   {"Agent 7 built version 0.1.16 at 15:13.", "It costs $3.75."},
	} {
		if got := sentences(text); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
