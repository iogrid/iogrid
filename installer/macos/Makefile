# The macOS package, one file for every Mac: the program, the menu bar app and the script
# that makes a service of the first and starts the second for the person at the screen.
#
#   make programs ARM64=<iogridd file> AMD64=<iogridd file>     dist/Mac.tar.gz
#   make package                                                dist/iogrid.pkg, and
#                                                               dist/iogrid.pkg.order with
#                                                               the sums of what is in it
#
# Two steps, because Apple's signature comes in twice, each time from a service that keeps
# the keys: first into the two programs, then onto the package around them. So `package`
# takes the programs out of dist/Mac.tar.gz, which is by then the signed one of a release.
# Neither step needs a key, and neither signs. See docs/adr/0011.
#
#   make package VPN=vpn/build/iogrid-vpn-component.pkg         brings the VPN (vpn/) along. Not
#                                                               the default: the signing service
#                                                               does not know that package yet

VERSION ?= $(shell sed -n 's/^version = "\(.*\)"/\1/p' ../../daemon/Cargo.toml | head -n 1)
ARM64   ?= ../../daemon/target/aarch64-apple-darwin/release/iogridd
AMD64   ?= ../../daemon/target/x86_64-apple-darwin/release/iogridd
# Of the source, for the order. A Mac of ioGrid gets the source without Git, and is told.
COMMIT  ?= $(shell git rev-parse HEAD)

VPN     ?=
WITH_VPN = -e 's|^.*>iogrid-component.pkg</pkg-ref>|&<pkg-ref id="io.iogrid.vpn" auth="root" version="$(VERSION)">$(notdir $(VPN))</pkg-ref>|' \
	-e 's|<pkg-ref id="org.iogrid.daemon"/>|&<pkg-ref id="io.iogrid.vpn"/>|'

PROGRAMS := dist/Mac.tar.gz
PKG      := dist/iogrid.pkg

MAC     := build/mac
APP     := $(MAC)/iogridd.app/Contents
ROOT    := build/root
SCRIPTS := build/scripts

SWIFT = swift build --package-path statusbar -c release --arch

.PHONY: all programs package clean

all:
	$(MAKE) programs
	$(MAKE) package

programs:
	test -n "$(VERSION)"
	rm -rf $(MAC) $(PROGRAMS)
	mkdir -p dist build $(APP)/MacOS $(APP)/Resources
	lipo -create "$(ARM64)" "$(AMD64)" -output $(MAC)/iogridd
	$(SWIFT) arm64
	$(SWIFT) x86_64
	lipo -create "$$($(SWIFT) arm64 --show-bin-path)/iogridd-statusbar" \
		"$$($(SWIFT) x86_64 --show-bin-path)/iogridd-statusbar" \
		-output $(APP)/MacOS/iogridd-statusbar
	sed 's/__VERSION__/$(VERSION)/g' app/Contents/Info.plist > $(APP)/Info.plist
	cp app/Contents/PkgInfo $(APP)/PkgInfo
	cp app/Contents/Resources/ioGrid.icns $(APP)/Resources/ioGrid.icns
	plutil -lint $(APP)/Info.plist
	# macOS can read it, or the app has no picture and nobody hears of it.
	iconutil --convert iconset --output build/ioGrid.iconset $(APP)/Resources/ioGrid.icns
	lipo $(MAC)/iogridd -verify_arch arm64 x86_64
	lipo $(APP)/MacOS/iogridd-statusbar -verify_arch arm64 x86_64
	./oldest.sh $(MAC)/iogridd $(APP)/MacOS/iogridd-statusbar
	chmod 755 $(MAC)/iogridd $(APP)/MacOS/iogridd-statusbar
	# For whoever releases the order to sign them: not only from the archive itself.
	shasum -a 256 $(MAC)/iogridd $(APP)/MacOS/iogridd-statusbar
	# Nothing but the files: no name of who has built it, and none of the extra files in
	# which a Mac keeps what an archive has no place for.
	# ustar: the other format stores a program with holes as a sparse file, which the signing service refuses.
	COPYFILE_DISABLE=1 tar --format ustar --no-xattrs --uid 0 --gid 0 --uname root --gname wheel \
		-czf $(PROGRAMS) -C $(MAC) iogridd iogridd.app
	python3 plain-tar.py $(PROGRAMS) 9

package:
	test -n "$(VERSION)"
	rm -rf $(MAC) $(ROOT) $(SCRIPTS) $(PKG)
	mkdir -p dist $(MAC) $(ROOT)/usr/local/iogrid/package $(ROOT)/Applications $(SCRIPTS)
	tar -xzf $(PROGRAMS) -C $(MAC)
	# Not at its final place: install.sh puts it there, and can go back to the
	# old one if the new one does not come up.
	mv $(MAC)/iogridd $(ROOT)/usr/local/iogrid/package/iogridd
	mv $(MAC)/iogridd.app $(ROOT)/Applications/iogridd.app
	# There is nothing else in it.
	rmdir $(MAC)
	test "$$(plutil -extract CFBundleShortVersionString raw $(ROOT)/Applications/iogridd.app/Contents/Info.plist)" = "$(VERSION)"
	install -m 755 scripts/postinstall ../install.sh $(SCRIPTS)/
	install -m 644 launchagents/io.iogrid.statusbar.plist $(SCRIPTS)/
	# The signing service takes these rights and no others, and nothing that is hidden.
	find $(ROOT) -type d -exec chmod 755 {} +
	find $(ROOT) -type f -exec chmod 644 {} +
	chmod 755 $(ROOT)/usr/local/iogrid/package/iogridd $(ROOT)/Applications/iogridd.app/Contents/MacOS/iogridd-statusbar
	xattr -cr $(ROOT) $(SCRIPTS)
	# Without this macOS would install the app over any other copy it knows.
	pkgbuild --analyze --root $(ROOT) build/components.plist
	plutil -replace 0.BundleIsRelocatable -bool NO build/components.plist
	pkgbuild --root $(ROOT) --component-plist build/components.plist --scripts $(SCRIPTS) \
		--identifier org.iogrid.daemon --version $(VERSION) --install-location / \
		--ownership recommended build/iogrid-component.pkg
	$(if $(VPN),cp "$(VPN)" build/)
	sed -e 's/__VERSION__/$(VERSION)/g' $(if $(VPN),$(WITH_VPN)) distribution.xml > build/distribution.xml
	productbuild --distribution build/distribution.xml --resources Resources \
		--package-path build $(PKG)
	# No pipe: make would not notice that the first part of it has failed.
	python3 order.py "$(COMMIT)" $(PKG) $(SCRIPTS) Resources build/distribution.xml > $(PKG).order
	cat $(PKG).order

clean:
	rm -rf build dist statusbar/.build
