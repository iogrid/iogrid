package main

import (
	"slices"
	"testing"
)

func TestPhones_PlatformsOf(t *testing.T) {
	for list, want := range map[string][]string{
		"": {"android", "ios"}, " ": {"android", "ios"}, "off": nil, "android": {"android"}, " ios , android ": {"ios", "android"},
	} {
		if got, err := platformsOf(list); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q, %v", list, got, err)
		}
	}
	for _, list := range []string{"on", "none", "android;ios", "android,", "OFF"} {
		if got, err := platformsOf(list); err == nil {
			t.Errorf("%q is taken for %q", list, got)
		}
	}
}
