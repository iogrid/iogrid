# SPDX-License-Identifier: MIT
#
# Copyright (C) 2018-2019 Jason A. Donenfeld <Jason@zx2c4.com>. All Rights Reserved.

# These are generally passed to us by xcode, but we set working defaults for standalone compilation too.
ARCHS ?= x86_64 arm64
PLATFORM_NAME ?= macosx
SDKROOT ?= $(shell xcrun --sdk $(PLATFORM_NAME) --show-sdk-path)
CONFIGURATION_BUILD_DIR ?= $(CURDIR)/out
CONFIGURATION_TEMP_DIR ?= $(CURDIR)/.tmp

export PATH := $(PATH):/usr/local/bin:/opt/homebrew/bin
export CC ?= clang
LIPO ?= lipo
DESTDIR ?= $(CONFIGURATION_BUILD_DIR)
BUILDDIR ?= $(CONFIGURATION_TEMP_DIR)/wireguard-go-bridge

CFLAGS_PREFIX := $(if $(DEPLOYMENT_TARGET_CLANG_FLAG_NAME),-$(DEPLOYMENT_TARGET_CLANG_FLAG_NAME)=$($(DEPLOYMENT_TARGET_CLANG_ENV_NAME)),) -isysroot $(SDKROOT) -arch
GOARCH_arm64 := arm64
GOARCH_x86_64 := amd64
GOOS_macosx := darwin
GOOS_iphoneos := ios
# iogrid (Closes #610): map iphonesimulator to GOOS=ios so cgo runtime
# compiles `gcc_signal_ios_nolldb.c` (build-tagged `!lldb && ios && arm64`).
# That file provides `darwin_arm_init_mach_exception_handler` and
# `darwin_arm_init_thread_exception_port`, which `gcc_darwin_arm64.c`
# references under `#if TARGET_OS_IPHONE` (TRUE when SDKROOT points at
# the iphonesimulator SDK). Without GOOS=ios those symbols are undefined
# at xcodebuild link time, producing:
#   Undefined symbols for architecture arm64:
#     "_darwin_arm_init_mach_exception_handler", referenced from
#         _x_cgo_init in libwg-go.a[arm64][9](000006.o)
#     "_darwin_arm_init_thread_exception_port", referenced from
#         _threadentry in libwg-go.a[arm64][9](000006.o)
# Upstream Makefile omits this mapping because their build runs inside
# Xcode where empty GOOS still works for the simulator slice (host=darwin),
# but xcodebuild + Go 1.23 on Xcode 26 trips the strict-mode ld which
# refuses the unresolved iOS-only symbols. Ref: golang/go#47228.
GOOS_iphonesimulator := ios

# iogrid: the folder of the Go program that becomes the library. The iPhone app has one of its own (mobile/iphone/engine).
# Its go.mod may name a newer Go than the one that is installed: then that one is copied and patched.
ENGINE ?= .

build: $(DESTDIR)/libwg-go.a
version-header: $(DESTDIR)/wireguard-go-version.h

REAL_GOROOT := $(shell cd "$(ENGINE)" && go env GOROOT 2>/dev/null)
export GOROOT := $(BUILDDIR)/goroot
$(GOROOT)/.prepared:
	[ -n "$(REAL_GOROOT)" ]
	mkdir -p "$(GOROOT)"
	rsync -a --delete --exclude=pkg/obj/go-build "$(REAL_GOROOT)/" "$(GOROOT)/"
	chmod -R u+w "$(GOROOT)"
	cat goruntime-*.diff | patch -p1 -f -N -r- -d "$(GOROOT)"
	touch "$@"

define libwg-go-a
$(BUILDDIR)/libwg-go-$(1).a: export CGO_ENABLED := 1
$(BUILDDIR)/libwg-go-$(1).a: export CGO_CFLAGS := $(CFLAGS_PREFIX) $(ARCH)
$(BUILDDIR)/libwg-go-$(1).a: export CGO_LDFLAGS := $(CFLAGS_PREFIX) $(ARCH)
$(BUILDDIR)/libwg-go-$(1).a: export GOOS := $(GOOS_$(PLATFORM_NAME))
$(BUILDDIR)/libwg-go-$(1).a: export GOARCH := $(GOARCH_$(1))
$(BUILDDIR)/libwg-go-$(1).a: export GOTOOLCHAIN := local
$(BUILDDIR)/libwg-go-$(1).a: $(GOROOT)/.prepared $(ENGINE)/go.mod
	"$(GOROOT)/bin/go" build -C "$(ENGINE)" -ldflags=-w -trimpath -v -o "$(BUILDDIR)/libwg-go-$(1).a" -buildmode c-archive
	rm -f "$(BUILDDIR)/libwg-go-$(1).h"
endef
$(foreach ARCH,$(ARCHS),$(eval $(call libwg-go-a,$(ARCH))))

$(DESTDIR)/wireguard-go-version.h: go.mod $(GOROOT)/.prepared
	 sed -E -n 's/.*golang\.zx2c4\.com\/wireguard +v[0-9.]+-[0-9]+-([0-9a-f]{8})[0-9a-f]{4}.*/#define WIREGUARD_GO_VERSION "\1"/p' "$<" > "$@"

$(DESTDIR)/libwg-go.a: $(foreach ARCH,$(ARCHS),$(BUILDDIR)/libwg-go-$(ARCH).a)
	@mkdir -vp "$(DESTDIR)"
	$(LIPO) -create -output "$@" $^

clean:
	rm -rf "$(BUILDDIR)" "$(DESTDIR)/libwg-go.a" "$(DESTDIR)/wireguard-go-version.h"

install: build

.PHONY: clean build version-header install
