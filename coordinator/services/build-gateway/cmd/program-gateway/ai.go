package main

import (
	"context"
	"errors"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// buildAI returns the routes for AI in the form of OpenAI (docs/contracts/programs-v1.md).
func buildAI(_ context.Context, _ parts, _ line.Lines) (func(chi.Router), error) {
	switch on, err := isOn("PROGRAM_GATEWAY_AI"); {
	case err != nil:
		return nil, err
	case on:
		return nil, errors.New("PROGRAM_GATEWAY_AI: this version has no door for AI")
	}
	return off("/v1/ai/chat/completions", "/v1/ai/audio/transcriptions", "/v1/ai/audio/speech"), nil
}
