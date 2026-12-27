//go:build transcribe

package main

/*
#include <stdatomic.h>
#include <stdlib.h>
#include <transcribe.h>

static bool gone(void * flag) { return atomic_load((atomic_int *) flag) != 0; }
static void stop_when(struct transcribe_session * s, void * flag) { transcribe_set_abort_callback(s, gone, flag); }
static void set(void * flag, int to) { atomic_store((atomic_int *) flag, to); }
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"unsafe"
)

// library is a model that transcribe.cpp has loaded. Only one call may use it at a time.
type library struct {
	model   *C.struct_transcribe_model
	session *C.struct_transcribe_session
	words   bool
	gone    unsafe.Pointer // an atomic_int: nobody waits for the answer any more
}

func fault(what string, status C.transcribe_status) error {
	return fmt.Errorf("%s: %s", what, C.GoString(C.transcribe_status_string(C.int(status))))
}

func load(file string, threads int, processor bool) (ear, error) {
	name := C.CString(file)
	defer C.free(unsafe.Pointer(name))
	var how C.struct_transcribe_model_load_params
	C.transcribe_model_load_params_init(&how)
	how.backend = C.TRANSCRIBE_BACKEND_METAL
	if processor {
		how.backend = C.TRANSCRIBE_BACKEND_CPU
	}
	l := &library{gone: C.calloc(1, C.sizeof_atomic_int)}
	if status := C.transcribe_model_load_file(name, &how, &l.model); status != C.TRANSCRIBE_OK {
		return nil, fault("the model does not load", status)
	}
	var session C.struct_transcribe_session_params
	C.transcribe_session_params_init(&session)
	session.n_threads = C.int(threads)
	if status := C.transcribe_session_init(l.model, &session, &l.session); status != C.TRANSCRIBE_OK {
		return nil, fault("the model does not begin", status)
	}
	var can C.struct_transcribe_capabilities
	C.transcribe_capabilities_init(&can)
	if status := C.transcribe_model_get_capabilities(l.model, &can); status != C.TRANSCRIBE_OK {
		return nil, fault("the model does not say what it can", status)
	}
	l.words = can.max_timestamp_kind >= C.TRANSCRIBE_TIMESTAMPS_WORD
	C.stop_when(l.session, l.gone)
	return l, nil
}

func (l *library) hear(ctx context.Context, samples []float32, language string) (*heard, error) {
	if len(samples) == 0 {
		return nil, errors.New("there is no sound")
	}
	C.set(l.gone, 0)
	done := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			C.set(l.gone, 1)
		case <-done:
		}
	}()
	defer func() { close(done); <-watched }()

	var how C.struct_transcribe_run_params
	C.transcribe_run_params_init(&how)
	how.timestamps = C.TRANSCRIBE_TIMESTAMPS_SEGMENT
	if l.words {
		how.timestamps = C.TRANSCRIBE_TIMESTAMPS_WORD
	}
	if language != "" {
		how.language = C.CString(language)
		defer C.free(unsafe.Pointer(how.language))
	}
	switch status := C.transcribe_run(l.session, (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)), &how); status {
	case C.TRANSCRIBE_OK:
	case C.TRANSCRIBE_ERR_UNSUPPORTED_LANGUAGE:
		return nil, errLanguage
	default:
		// Also when it did not come to an end: then it repeats what nobody has said.
		return nil, fault("the model fails", status)
	}
	h := &heard{Language: language, Segments: []segment{}}
	if said := C.GoString(C.transcribe_detected_language(l.session)); said != "" {
		h.Language = said
	}
	seconds := func(ms C.int64_t) float64 { return float64(ms) / 1000 }
	for i := range C.transcribe_n_segments(l.session) {
		var s C.struct_transcribe_segment
		C.transcribe_segment_init(&s)
		if status := C.transcribe_get_segment(l.session, i, &s); status != C.TRANSCRIBE_OK {
			return nil, fault("a part cannot be read", status)
		}
		one := segment{ID: int(i), Start: seconds(s.t0_ms), End: seconds(s.t1_ms), Text: C.GoString(s.text), Words: []word{}}
		for j := s.first_word; j < s.first_word+s.n_words; j++ {
			var w C.struct_transcribe_word
			C.transcribe_word_init(&w)
			if status := C.transcribe_get_word(l.session, j, &w); status != C.TRANSCRIBE_OK {
				return nil, fault("a word cannot be read", status)
			}
			one.Words = append(one.Words, word{" " + C.GoString(w.text), seconds(w.t0_ms), seconds(w.t1_ms)})
		}
		h.Segments = append(h.Segments, one)
	}
	if whole := C.GoString(C.transcribe_full_text(l.session)); len(h.Segments) == 0 && whole != "" {
		h.Segments = append(h.Segments, segment{End: float64(len(samples)) / rate, Text: whole, Words: []word{}})
	}
	return h, nil
}
