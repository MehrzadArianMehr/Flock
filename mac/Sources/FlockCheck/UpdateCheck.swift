import CryptoKit
import Foundation
@testable import FlockCore

/// Real downloads from a stand-in for GitHub on this Mac, of small apps made
/// here, installed over each other.
struct UpdateCheck {
    let folder = URL(fileURLWithPath: NSTemporaryDirectory()).resolvingSymlinksInPath().appending(path: "update-check-\(UUID().uuidString.prefix(8))")
    let port = Int.random(in: 22000..<29000)

    @discardableResult func shell(_ path: String, _ arguments: [String]) -> (status: Int32, output: String) {
        let process = Process(), pipe = Pipe()
        process.executableURL = URL(fileURLWithPath: path)
        process.arguments = arguments
        process.standardOutput = pipe
        process.standardError = pipe
        do { try process.run() } catch { return (-1, "\(error)") }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return (process.terminationStatus, String(decoding: data, as: UTF8.self))
    }

    /// An app without a window. A working one says that it started.
    func make(_ version: String, at place: URL, id: String = "test.update.check", works: Bool = true) throws {
        let contents = place.appending(path: "Contents")
        try FileManager.default.createDirectory(at: contents.appending(path: "MacOS"), withIntermediateDirectories: true)
        let code = folder.appending(path: "main.c")
        try "#include <stdio.h>\n#include <unistd.h>\nint main(void) { if (\(works ? 1 : 0)) { FILE *f = fopen(\"\(folder.path)/work/started\", \"w\"); if (f) fclose(f); f = fopen(\"\(folder.path)/ran-\(version)\", \"w\"); if (f) fclose(f); sleep(2); } return 0; }\n".write(to: code, atomically: true, encoding: .utf8)
        shell("/usr/bin/clang", ["-o", contents.appending(path: "MacOS/Tiny").path, code.path])
        let info: NSDictionary = ["CFBundleIdentifier": id, "CFBundleName": "Tiny", "CFBundleExecutable": "Tiny", "CFBundlePackageType": "APPL", "CFBundleShortVersionString": version, "LSUIElement": true, "LSMinimumSystemVersion": "13.0"]
        try info.write(to: contents.appending(path: "Info.plist"))
        shell("/usr/bin/codesign", ["--force", "--sign", "-", place.path])
    }

    func version(of app: URL) -> String { NSDictionary(contentsOf: app.appending(path: "Contents/Info.plist"))?["CFBundleShortVersionString"] as? String ?? "none" }

    func run() async throws {
        expect(AppVersion("1.10.0")! > AppVersion("1.9.9")! && AppVersion("1.2")! == AppVersion("1.2.0")! && AppVersion("2.0")! > AppVersion("1.99.99")!, "versions compare by number")
        expect(["", "1.x", "v1.0", "1..2", "-1.0", "1.2.3.4.5"].allSatisfy { AppVersion($0) == nil }, "odd versions are refused")

        let manager = FileManager.default, site = folder.appending(path: "site"), work = folder.appending(path: "work")
        try manager.createDirectory(at: site.appending(path: "repos/me/tiny/releases"), withIntermediateDirectories: true)
        defer { try? manager.removeItem(at: folder) }
        let server = Process()
        server.executableURL = URL(fileURLWithPath: "/usr/bin/python3")
        server.arguments = ["-m", "http.server", "\(port)", "--bind", "127.0.0.1", "--directory", site.path]
        server.standardOutput = FileHandle.nullDevice
        server.standardError = FileHandle.nullDevice
        try server.run()
        defer { server.terminate() }

        var source = UpdateSource(repository: "me/tiny", file: ("Tiny-", ".zip"))
        source.api = URL(string: "http://127.0.0.1:\(port)")!
        /// Publishes `app` as a release.
        func publish(_ app: URL, as version: String, tag: String? = nil, digest: String? = nil) throws {
            let zip = site.appending(path: "Tiny-\(version).zip")
            try? manager.removeItem(at: zip)
            shell("/usr/bin/ditto", ["-c", "-k", "--keepParent", app.path, zip.path])
            let data = try Data(contentsOf: zip)
            let sum = "sha256:" + SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
            let answer: [String: Any] = ["tag_name": tag ?? "v\(version)", "body": "New", "assets": [["name": zip.lastPathComponent, "size": data.count, "digest": digest ?? sum, "browser_download_url": "http://127.0.0.1:\(port)/\(zip.lastPathComponent)"]]]
            try JSONSerialization.data(withJSONObject: answer).write(to: site.appending(path: "repos/me/tiny/releases/latest"))
        }
        let installed = folder.appending(path: "My Apps/Tiny.app"), new = folder.appending(path: "made/Tiny.app")
        try make("1.0.0", at: installed)
        try make("1.1.0", at: new)
        for _ in 0..<50 { if (try? await source.latest()) != nil || manager.fileExists(atPath: site.path) && shell("/usr/bin/nc", ["-z", "127.0.0.1", "\(port)"]).status == 0 { break }; try await Task.sleep(for: .milliseconds(100)) }
        expect(try await source.latest() == nil, "an app without releases has no update")

        func prepare() async -> Result<StagedUpdate, UpdateError> {
            do {
                guard let release = try await source.latest() else { return .failure(.failed("none")) }
                return .success(try await StagedUpdate.prepare(release, replacing: installed, in: work, hasInstaller: false))
            } catch { return .failure(error as? UpdateError ?? .failed("\(error)")) }
        }
        func refusal() async -> UpdateError? { if case let .failure(error) = await prepare() { error } else { nil } }

        // What must not be installed.
        try publish(new, as: "1.1.0", tag: "other-v1.1.0")
        expect(try await source.latest() == nil, "another product's release is ignored")
        try publish(new, as: "1.1.0", digest: "sha256:" + String(repeating: "0", count: 64))
        expect(await refusal() == .damaged, "a download with another checksum is refused")
        try publish(new, as: "1.2.0")
        expect(await refusal() == .wrongApp, "a download that isn't the announced version is refused")
        let stranger = folder.appending(path: "stranger/Tiny.app")
        try make("1.1.0", at: stranger, id: "test.somebody.else")
        try publish(stranger, as: "1.1.0")
        expect(await refusal() == .wrongApp, "another app is refused")
        let changed = folder.appending(path: "changed/Tiny.app")
        try make("1.1.0", at: changed)
        let handle = try FileHandle(forWritingTo: changed.appending(path: "Contents/Info.plist"))
        try handle.seekToEnd(); try handle.write(contentsOf: Data("<!-- -->\n".utf8)); try handle.close()
        try publish(changed, as: "1.1.0")
        expect(await refusal() == .damaged, "an app changed after signing is refused")
        expect(version(of: installed) == "1.0.0" && !manager.fileExists(atPath: work.path), "refusing changes nothing and leaves nothing")

        /// Installs what is published, as if an app that quits after a second had asked.
        func install() async throws {
            let staged = try await prepare().get()
            let app = Process()
            app.executableURL = URL(fileURLWithPath: "/bin/sleep")
            app.arguments = ["1"]
            try app.run()
            let old = try staged.swap(with: installed)
            try staged.finish(installed, old: old, opening: .back, installer: nil, pid: app.processIdentifier)
            expect(!manager.fileExists(atPath: folder.appending(path: "ran-\(staged.version)").path), "it waits until the app has quit")
        }
        func wait(_ seconds: Int, until isDone: () -> Bool) async throws { for _ in 0..<(seconds * 5) where !isDone() { try await Task.sleep(for: .milliseconds(200)) } }
        try publish(new, as: "1.1.0")
        try await install()
        try await wait(30) { !manager.fileExists(atPath: work.path) }
        expect(version(of: installed) == "1.1.0" && manager.fileExists(atPath: folder.appending(path: "ran-1.1.0").path), "the new version is in place and running")
        expect(!manager.fileExists(atPath: work.path), "nothing of the update is left")
        expect(shell("/usr/bin/codesign", ["--verify", "--strict", installed.path]).status == 0, "its signature is intact")
        expect(!shell("/usr/bin/xattr", ["-r", installed.path]).output.contains("quarantine"), "macOS won't ask about it again")

        let broken = folder.appending(path: "broken/Tiny.app")
        try make("1.3.0", at: broken, works: false)
        try publish(broken, as: "1.3.0")
        try await install()
        try await wait(90) { manager.fileExists(atPath: work.appending(path: "failed").path) }
        expect(version(of: installed) == "1.1.0", "a version that doesn't start is taken back")
        expect((try? String(contentsOf: work.appending(path: "failed"), encoding: .utf8))?.hasPrefix("1.3.0\n") == true, "and named, so it isn't tried again")

        // Downloads that bring their own installer, in a folder.
        let kit = folder.appending(path: "kit/Tiny 1.4.0")
        try make("1.4.0", at: kit.appending(path: "Tiny.app"))
        try publish(kit, as: "1.4.0")
        guard let release = try await source.latest() else { return expect(false, "the release is found") }
        do { _ = try await StagedUpdate.prepare(release, replacing: installed, in: work, hasInstaller: true); expect(false, "a download without its installer is refused") }
        catch { expect(error as? UpdateError == .wrongApp, "a download without its installer is refused") }
        for (works, wanted) in [(false, "1.1.0"), (true, "1.4.0")] {
            try "echo \"$@\" > '\(folder.path)/arguments'\n\(works ? "" : "echo No room. >&2; exit 1\n")rm -rf '\(installed.path)' && cp -R \"$3\" '\(installed.path)'\n".write(to: kit.appending(path: "install.sh"), atomically: true, encoding: .utf8)
            try publish(kit, as: "1.4.0")
            // The copy opened a moment ago has quit by then.
            try await Task.sleep(for: .seconds(4))
            let staged = try await StagedUpdate.prepare(try await source.latest()!, replacing: installed, in: work, hasInstaller: true)
            try? manager.removeItem(at: folder.appending(path: "ran-\(wanted)"))
            try staged.finish(installed, old: nil, opening: .back, installer: ["--reuse"], pid: 99_999_999)
            try await wait(30) { manager.fileExists(atPath: folder.appending(path: "ran-\(wanted)").path) }
            expect(version(of: installed) == wanted && manager.fileExists(atPath: folder.appending(path: "ran-\(wanted)").path), "installer \(works ? "worked" : "failed"): \(wanted) runs")
            let said = try? String(contentsOf: work.appending(path: "failed"), encoding: .utf8)
            expect(said == (works ? nil : "1.4.0\nNo room.\n"), "its reason is passed on: \(said ?? "none")")
        }
        expect((try? String(contentsOf: folder.appending(path: "arguments"), encoding: .utf8))?.hasPrefix("--reuse --app /") == true, "the installer gets its options")
    }
}
