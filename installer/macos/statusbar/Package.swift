// swift-tools-version:5.9
//
// iogridd-statusbar: the menu bar icon of iogrid. It talks to the iogridd
// service and to the VPN service over their Unix sockets.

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
            // Into the program: the signing service takes an app with no other files in it.
            resources: [.embedInCode("land.bin")],
            linkerSettings: [
                .linkedFramework("Cocoa"),
            ]
        ),
        .testTarget(name: "IogriddStatusbarTests", dependencies: ["IogriddStatusbar"]),
    ]
)
