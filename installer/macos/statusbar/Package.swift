// swift-tools-version:5.9
//
// iogridd-statusbar: ioGrid on a Mac, the window and the sign at the top of the screen. It talks to the iogridd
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
            resources: [.embedInCode("land.bin"), .embedInCode("mark.jpg")],
            linkerSettings: [
                .linkedFramework("Cocoa"),
            ]
        ),
        .testTarget(name: "IogriddStatusbarTests", dependencies: ["IogriddStatusbar"]),
    ]
)
