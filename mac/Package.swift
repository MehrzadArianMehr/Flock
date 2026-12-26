// swift-tools-version: 6.1
import PackageDescription

let package = Package(
    name: "Flock",
    platforms: [.macOS(.v15)],
    products: [
        .executable(name: "Flock", targets: ["Flock"]),
        .executable(name: "flock-check", targets: ["FlockCheck"]),
    ],
    targets: [
        .target(name: "FlockCore"),
        .executableTarget(name: "Flock", dependencies: ["FlockCore"]),
        .executableTarget(name: "FlockCheck", dependencies: ["FlockCore"]),
    ]
)
