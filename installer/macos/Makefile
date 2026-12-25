# The macOS package (.pkg): the program, the menu bar app and the script that
# makes a service of the first and starts the second for the person at the screen.
#
#   make ARCH=arm64|amd64 DAEMON_BIN=<iogridd file>
#
# Result: dist/iogrid-darwin-ARCH.pkg. It is signed and notarized only if
# APPLE_DEVELOPER_ID is set ("Developer ID Installer: ...").

VERSION    ?= $(shell sed -n 's/^version = "\(.*\)"/\1/p' ../../daemon/Cargo.toml | head -n 1)
ARCH       ?= arm64
DAEMON_BIN ?= ../../daemon/target/release/iogridd

APPLE_DEVELOPER_ID   ?=
APPLE_NOTARY_PROFILE ?= iogrid-notary

ROOT    := build/root
SCRIPTS := build/scripts
APP     := $(ROOT)/Applications/iogridd.app/Contents
PKG     := dist/iogrid-darwin-$(ARCH).pkg

# What Swift and the macOS Installer call the same processors.
SWIFT_ARCH_amd64 := x86_64
SWIFT_ARCH_arm64 := arm64
SWIFT_ARCH       := $(SWIFT_ARCH_$(ARCH))

.PHONY: all clean

all:
	test -f "$(DAEMON_BIN)"
	test -n "$(SWIFT_ARCH)"
	rm -rf build $(PKG)
	mkdir -p dist $(ROOT)/usr/local/iogrid/package $(APP)/MacOS $(SCRIPTS)
	# Not at its final place: install.sh puts it there, and can go back to the
	# old one if the new one does not come up.
	install -m 755 "$(DAEMON_BIN)" $(ROOT)/usr/local/iogrid/package/iogridd
	cd statusbar && swift build -c release --arch $(SWIFT_ARCH)
	install -m 755 "$$(cd statusbar && swift build -c release --arch $(SWIFT_ARCH) --show-bin-path)/iogridd-statusbar" $(APP)/MacOS/
	sed 's/__VERSION__/$(VERSION)/g' app/Contents/Info.plist > $(APP)/Info.plist
	cp app/Contents/PkgInfo $(APP)/PkgInfo
	install -m 755 scripts/postinstall ../install.sh $(SCRIPTS)/
	cp launchagents/io.iogrid.statusbar.plist $(SCRIPTS)/
	# Without this macOS would install the app over any other copy it knows.
	pkgbuild --analyze --root $(ROOT) build/components.plist
	plutil -replace 0.BundleIsRelocatable -bool NO build/components.plist
	pkgbuild --root $(ROOT) --component-plist build/components.plist --scripts $(SCRIPTS) \
		--identifier org.iogrid.daemon --version $(VERSION) --install-location / \
		build/iogrid-component.pkg
	sed -e 's/__VERSION__/$(VERSION)/g' -e 's/__HOST_ARCH__/$(SWIFT_ARCH)/' distribution.xml > build/distribution.xml
	productbuild --distribution build/distribution.xml --resources Resources \
		--package-path build --version $(VERSION) $(PKG)
	@if [ -n "$(APPLE_DEVELOPER_ID)" ]; then \
		productsign --sign "$(APPLE_DEVELOPER_ID)" $(PKG) build/signed.pkg && \
		mv build/signed.pkg $(PKG) && \
		xcrun notarytool submit $(PKG) --keychain-profile "$(APPLE_NOTARY_PROFILE)" --wait && \
		xcrun stapler staple $(PKG); \
	else \
		echo "APPLE_DEVELOPER_ID is not set: $(PKG) is not signed"; \
	fi

clean:
	rm -rf build dist statusbar/.build
