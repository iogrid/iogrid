# The small package: the VPN for a Mac that does nothing for others. It brings the program iogrid-vpn with its service,
# and the app with the sign at the top of the screen. That app is the one of the big package (../Makefile), byte by
# byte, so a Mac with both packages has one.
#
#   make program ARM64=<iogrid-vpn file> AMD64=<iogrid-vpn file>    dist/VPN.tar.gz
#   make package                                                    dist/iogrid-vpn.pkg, and its order
#   make dmg                                                        dist/iogrid-vpn.dmg, which people download
#
# Three steps, because Apple's signature comes in between, as for the big package: first into the program, then onto
# the package. `package` takes the signed app out of the Mac.tar.gz of the same version. Nothing here needs a key.

VERSION ?= $(shell sed -n 's/^version = "\(.*\)"/\1/p' ../../../daemon/Cargo.toml | head -n 1)
COMMIT  ?= $(shell git rev-parse HEAD)
# HERE THE REAL PROGRAM COMES IN: what `go build ./cmd/iogrid-vpn` in vpn/ makes for both kinds of Mac. Without it the
# stand-in takes its place, for trials: it answers the menu, and nobody's connection changes.
ARM64   ?= build/stand-in-arm64
AMD64   ?= build/stand-in-x86_64
APPS    ?= ../dist/Mac.tar.gz

PROGRAM := dist/VPN.tar.gz
PKG     := dist/iogrid-vpn.pkg
DMG     := dist/iogrid-vpn.dmg
# The program, its service and the package have one name.
NAME    := io.iogrid.vpn

ROOT    := build/root
FOLDER  := $(ROOT)/Library/Application Support/iogrid-vpn
SCRIPTS := build/scripts
PAGES   := build/pages

.PHONY: program package dmg clean

build/stand-in-%: stand-in.swift
	mkdir -p build
	swiftc -O -target $*-apple-macos13.0 $< -o $@

program: $(ARM64) $(AMD64)
	rm -rf build/program $(PROGRAM)
	mkdir -p dist build/program
	lipo -create "$(ARM64)" "$(AMD64)" -output build/program/$(NAME)
	lipo build/program/$(NAME) -verify_arch arm64 x86_64
	../oldest.sh build/program/$(NAME)
	chmod 755 build/program/$(NAME)
	# For whoever releases the order to sign it.
	shasum -a 256 build/program/$(NAME)
	build/program/$(NAME) version
	COPYFILE_DISABLE=1 tar --format ustar --no-xattrs --uid 0 --gid 0 --uname root --gname wheel \
		-czf $(PROGRAM) -C build/program $(NAME)
	python3 ../plain-tar.py $(PROGRAM) 1

package:
	test -n "$(VERSION)"
	rm -rf $(ROOT) $(SCRIPTS) $(PAGES) $(PKG)
	mkdir -p dist $(ROOT)/Applications "$(FOLDER)/package" $(SCRIPTS) $(PAGES)
	# Not at its final place: "install" of the program puts it there.
	tar -xzf $(PROGRAM) -C "$(FOLDER)/package" $(NAME)
	tar -xzf $(APPS) -C $(ROOT)/Applications iogridd.app
	test "$$(plutil -extract CFBundleShortVersionString raw $(ROOT)/Applications/iogridd.app/Contents/Info.plist)" = "$(VERSION)"
	cp uninstall "$(FOLDER)/uninstall"
	install -m 755 scripts/postinstall $(SCRIPTS)/
	install -m 644 ../launchagents/io.iogrid.statusbar.plist $(SCRIPTS)/
	install -m 644 Resources/*.html $(PAGES)/
	find $(ROOT) -type d -exec chmod 755 {} +
	find $(ROOT) -type f -exec chmod 644 {} +
	chmod 755 "$(FOLDER)/package/$(NAME)" "$(FOLDER)/uninstall" $(ROOT)/Applications/iogridd.app/Contents/MacOS/iogridd-statusbar
	xattr -cr $(ROOT) $(SCRIPTS) $(PAGES)
	# Without this macOS would install the app over any other copy it knows.
	pkgbuild --analyze --root $(ROOT) build/components.plist
	plutil -replace 0.BundleIsRelocatable -bool NO build/components.plist
	pkgbuild --root $(ROOT) --component-plist build/components.plist --scripts $(SCRIPTS) \
		--identifier $(NAME) --version $(VERSION) --install-location / \
		--ownership recommended build/iogrid-vpn-component.pkg
	sed -e 's/__VERSION__/$(VERSION)/g' distribution.xml > build/distribution.xml
	productbuild --distribution build/distribution.xml --resources $(PAGES) --package-path build $(PKG)
	python3 ../order.py "$(COMMIT)" $(PKG) $(SCRIPTS) $(PAGES) build/distribution.xml > $(PKG).order
	shasum -a 256 uninstall >> $(PKG).order
	cat $(PKG).order

# Around the package as it is then: signed, and with Apple's ticket.
dmg:
	rm -rf build/dmg $(DMG)
	mkdir -p build/dmg
	cp $(PKG) "build/dmg/ioGrid VPN.pkg"
	hdiutil create -volname "ioGrid VPN" -srcfolder build/dmg -fs HFS+ -format UDZO $(DMG)

clean:
	rm -rf build dist
