// swift-tools-version:5.9
//
// iogridd-statusbar: the menu bar icon of iogrid. It talks to the iogridd
// program over ~/.iogrid/run/iogridd.sock.

import PackageDescription

let package = Package(
    name: "iogridd-statusbar",
    platforms: [
        // The same as LSMinimumSystemVersion in ../app/Contents/Info.plist.
        .macOS(.v13),
    ],
    products: [
        .executable(name: "iogridd-statusbar", targets: ["IogriddStatusbar"]),
    ],
    targets: [
        .executableTarget(
            name: "IogriddStatusbar",
            path: "Sources/IogriddStatusbar",
            linkerSettings: [
                .linkedFramework("Cocoa"),
            ]
        ),
    ]
)
