import AppKit
import CryptoKit
import Foundation

/// A version such as 1.10.2, compared number by number.
public struct AppVersion: Comparable, Sendable, CustomStringConvertible {
    let parts: [Int]
    public let description: String

    public init?(_ text: String) {
        let parts = text.split(separator: ".", omittingEmptySubsequences: false).map { Int($0) }
        guard (1...4).contains(parts.count), parts.allSatisfy({ $0 != nil && $0! >= 0 }) else { return nil }
        self.parts = parts.map { $0! } + Array(repeating: 0, count: 4 - parts.count)
        description = text
    }

    public static func == (a: AppVersion, b: AppVersion) -> Bool { a.parts == b.parts }
    public static func < (a: AppVersion, b: AppVersion) -> Bool { a.parts.lexicographicallyPrecedes(b.parts) }
}

public enum UpdateError: LocalizedError, Equatable {
    case offline, busy, damaged, wrongApp, cannotReplace, moveFirst, failed(String)

    public var errorDescription: String? {
        switch self {
        case .offline: "GitHub couldn't be reached."
        case .busy: "GitHub is answering too many requests from this network. Try again in an hour."
        case .damaged: "The download was damaged, so it wasn't installed."
        case .wrongApp: "The download isn't this app, so it wasn't installed."
        case .cannotReplace: "This account can't replace the app where it is now. Move it to Applications."
        case .moveFirst: "Move the app to Applications and open it from there. Then it can update itself."
        case let .failed(why): why
        }
    }
}

/// Where an app's versions are published, and how one is put in place.
public struct UpdateSource: Sendable {
    public var repository: String
    public var tagPrefix = "v"
    /// The start and end of the download's name, around the version.
    public var file: (String, String)
    /// The arguments for the download's own install.sh. Nil when replacing
    /// the app is all there is to it.
    public var installer: [String]?
    var api = URL(string: "https://api.github.com")!

    public init(repository: String, tagPrefix: String = "v", file: (String, String), installer: [String]? = nil) {
        self.repository = repository
        self.tagPrefix = tagPrefix
        self.file = file
        self.installer = installer
        #if DEBUG
        // A stand-in for GitHub, for tests.
        if let server = ProcessInfo.processInfo.environment["UPDATE_SERVER"], let url = URL(string: server) { api = url }
        #endif
    }

    public var page: URL { URL(string: "https://github.com/\(repository)/releases")! }

    public struct Release: Sendable, Equatable {
        public let version: AppVersion
        public let notes: String
        let download: URL
        let sha256: String
        let size: Int
    }

    private struct Answer: Decodable {
        struct Asset: Decodable { let name: String, size: Int, digest: String?, browser_download_url: URL }
        let tag_name: String, body: String?, assets: [Asset]
    }

    /// The newest published version. Nil when it isn't for this app.
    public func latest() async throws -> Release? {
        var request = URLRequest(url: api.appending(path: "repos/\(repository)/releases/latest"), cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 30)
        request.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
        request.setValue("AppUpdater", forHTTPHeaderField: "User-Agent")
        guard let (data, response) = try? await URLSession.shared.data(for: request), let status = (response as? HTTPURLResponse)?.statusCode else { throw UpdateError.offline }
        switch status {
        case 200: return try release(in: data)
        case 404: return nil
        case 403, 429: throw UpdateError.busy
        default: throw UpdateError.offline
        }
    }

    func release(in data: Data) throws -> Release? {
        guard let answer = try? JSONDecoder().decode(Answer.self, from: data) else { throw UpdateError.offline }
        guard answer.tag_name.hasPrefix(tagPrefix), let version = AppVersion(String(answer.tag_name.dropFirst(tagPrefix.count))),
              let asset = answer.assets.first(where: { $0.name == file.0 + version.description + file.1 }) else { return nil }
        // Without a checksum there is nothing to check the download against.
        guard let digest = asset.digest, digest.hasPrefix("sha256:"), digest.count == 71 else { return nil }
        return Release(version: version, notes: answer.body ?? "", download: asset.browser_download_url, sha256: String(digest.dropFirst(7)), size: asset.size)
    }
}

/// One downloaded, checked version, waiting to take the app's place.
public struct StagedUpdate: Sendable {
    public let version: AppVersion
    let app: URL
    let folder: URL

    /// Downloads `release` into `folder` and proves that it is a newer,
    /// intact version of the app at `current`.
    static func prepare(_ release: UpdateSource.Release, replacing current: URL, in folder: URL, hasInstaller: Bool) async throws -> StagedUpdate {
        let manager = FileManager.default
        try? manager.removeItem(at: folder)
        try manager.createDirectory(at: folder, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        do {
            guard let (file, response) = try? await URLSession.shared.download(from: release.download), (response as? HTTPURLResponse)?.statusCode == 200 else { throw UpdateError.offline }
            let zip = folder.appending(path: "download.zip")
            try manager.moveItem(at: file, to: zip)
            let data = try Data(contentsOf: zip, options: .mappedIfSafe)
            guard data.count == release.size, SHA256.hash(data: data).map({ String(format: "%02x", $0) }).joined() == release.sha256 else { throw UpdateError.damaged }
            let contents = folder.appending(path: "new")
            guard await run("/usr/bin/ditto", ["-x", "-k", zip.path, contents.path]) else { throw UpdateError.damaged }
            try manager.removeItem(at: zip)
            // Some downloads hold the app in a folder, beside its installer.
            var place = contents
            var names = try manager.contentsOfDirectory(atPath: place.path).filter { !$0.hasPrefix(".") }
            if names.count == 1, !names[0].hasSuffix(".app") {
                place = place.appending(path: names[0])
                names = try manager.contentsOfDirectory(atPath: place.path)
            }
            let apps = names.filter { $0.hasSuffix(".app") }
            guard apps.count == 1, !hasInstaller || names.contains("install.sh") else { throw UpdateError.wrongApp }
            let app = place.appending(path: apps[0])
            try check(app, is: release.version, of: current)
            guard await run("/usr/bin/codesign", ["--verify", "--deep", "--strict", app.path]) else { throw UpdateError.damaged }
            return StagedUpdate(version: release.version, app: app, folder: folder)
        } catch {
            try? manager.removeItem(at: folder)
            throw error
        }
    }

    private static func check(_ app: URL, is version: AppVersion, of current: URL) throws {
        func info(_ app: URL) -> [String: Any] { NSDictionary(contentsOf: app.appending(path: "Contents/Info.plist")) as? [String: Any] ?? [:] }
        let new = info(app), old = info(current)
        for key in ["CFBundleIdentifier", "CFBundleName", "CFBundleExecutable"] {
            guard let name = old[key] as? String, name == new[key] as? String else { throw UpdateError.wrongApp }
        }
        guard AppVersion(new["CFBundleShortVersionString"] as? String ?? "") == version else { throw UpdateError.wrongApp }
        if let needed = AppVersion(new["LSMinimumSystemVersion"] as? String ?? "0") {
            let mac = ProcessInfo.processInfo.operatingSystemVersion
            guard needed <= AppVersion("\(mac.majorVersion).\(mac.minorVersion).\(mac.patchVersion)")! else { throw UpdateError.failed("Version \(version) needs macOS \(needed) or later.") }
        }
        guard Bundle(url: app)?.preflightArchitecture == true else { throw UpdateError.wrongApp }
    }

    private static func run(_ path: String, _ arguments: [String]) async -> Bool {
        await withCheckedContinuation { done in
            let process = Process()
            process.executableURL = URL(fileURLWithPath: path)
            process.arguments = arguments
            process.standardOutput = FileHandle.nullDevice
            process.standardError = FileHandle.nullDevice
            process.terminationHandler = { done.resume(returning: $0.terminationStatus == 0) }
            do { try process.run() } catch { process.terminationHandler = nil; done.resume(returning: false) }
        }
    }

    /// How the new version opens after it is in place.
    enum Opening: String { case front, back, not }

    /// Trades places with the app at `current`, in one step that can't stop
    /// halfway. The old version is then where the returned address says.
    func swap(with current: URL) throws -> URL {
        if renamex_np(app.path, current.path, UInt32(RENAME_SWAP)) == 0 { return app }
        guard errno == EXDEV else { throw UpdateError.cannotReplace }
        // The app is on another disk, so the new version goes there first.
        let near = current.deletingLastPathComponent().appending(path: ".\(current.lastPathComponent).update")
        try? FileManager.default.removeItem(at: near)
        do { try FileManager.default.copyItem(at: app, to: near) } catch { throw UpdateError.cannotReplace }
        guard renamex_np(near.path, current.path, UInt32(RENAME_SWAP)) == 0 else {
            try? FileManager.default.removeItem(at: near)
            throw UpdateError.cannotReplace
        }
        return near
    }

    /// Starts the script that waits for this app to quit and opens the new
    /// version, or runs the download's installer first.
    func finish(_ current: URL, old: URL?, opening: Opening, installer: [String]?, pid: Int32 = ProcessInfo.processInfo.processIdentifier) throws {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/bin/bash")
        let executable = (NSDictionary(contentsOf: current.appending(path: "Contents/Info.plist"))?["CFBundleExecutable"] as? String) ?? ""
        process.arguments = ["--noprofile", "--norc", "-p", "-c", Self.script, "update", "\(pid)", current.path, old?.path ?? app.path, folder.path, opening.rawValue, executable, version.description] + (installer ?? [])
        process.currentDirectoryURL = URL(fileURLWithPath: "/")
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        try process.run()
    }

    /// `other` is the old version, or the new one when an installer is to put
    /// it in place. The old version is kept until the new one has started. If
    /// that doesn't happen, the old one comes back.
    static let script = #"""
    set -u
    export PATH=/usr/bin:/bin:/usr/sbin:/sbin
    pid=$1 app=$2 other=$3 folder=$4 opening=$5 executable=$6 version=$7
    shift 7
    trap '' HUP
    show() {
      case "$opening" in front) open "$app" ;; back) open -g "$app" ;; esac
    }
    fail() { printf '%s\n%s\n' "$version" "$1" > "$folder/failed"; show; exit 1; }
    tries=0
    while kill -0 "$pid" 2> /dev/null; do
      tries=$((tries + 1))
      # It didn't want to quit after all.
      [ "$tries" -gt 1200 ] && exit 1
      sleep 0.1
    done
    if [ $# -gt 0 ]; then
      /bin/bash "$(dirname "$other")/install.sh" "$@" --app "$other" > "$folder/install.log" 2>&1 || fail "$(tail -n 3 "$folder/install.log")"
      show
      exit 0
    fi
    show
    tries=0
    while [ "$tries" -lt 240 ]; do
      [ -e "$folder/started" ] && { rm -rf "$other" "$folder"; exit 0; }
      tries=$((tries + 1))
      sleep 0.25
    done
    # Slow, but alive.
    ps -axo comm= | grep -Fxq "$app/Contents/MacOS/$executable" && exit 0
    mv "$app" "$folder/broken.app" && mv "$other" "$app"
    rm -rf "$folder/broken.app"
    fail "Version $version didn't start, so the previous one was put back."
    """#
}

/// Keeps one app up to date: looks on GitHub, downloads and checks a new
/// version, and puts it in place when the app isn't being used.
@MainActor @Observable
public final class Updater {
    public enum State: Equatable {
        case idle, checking, upToDate, downloading(AppVersion), ready(AppVersion), installing, failed(String)
    }

    public private(set) var state = State.idle
    public private(set) var lastCheck: Date?
    /// True while replacing the app would interrupt something.
    public private(set) var isWaiting = false
    public var isAutomatic: Bool { didSet { settings.set(isAutomatic, forKey: "updatesAutomatically"); if isAutomatic { wake() } } }
    public let current: AppVersion
    public var page: URL { source.page }

    @ObservationIgnored private let source: UpdateSource
    @ObservationIgnored private let bundle: URL
    @ObservationIgnored private let folder: URL
    @ObservationIgnored private let settings: UserDefaults
    @ObservationIgnored private var isBusy: @MainActor () -> Bool = { false }
    @ObservationIgnored private var staged: StagedUpdate?
    @ObservationIgnored private var loop: Task<Void, Never>?
    @ObservationIgnored private var isLeaving = false

    static let interval: TimeInterval = 6 * 3600

    public init(_ source: UpdateSource, bundle: Bundle = .main, settings: UserDefaults = .standard) {
        self.source = source
        self.bundle = bundle.bundleURL
        self.settings = settings
        current = AppVersion(bundle.infoDictionary?["CFBundleShortVersionString"] as? String ?? "") ?? AppVersion("0")!
        let name = source.repository.split(separator: "/").last.map(String.init) ?? "App"
        folder = URL.cachesDirectory.appending(path: "\(bundle.bundleIdentifier ?? name).update-\(name)")
        isAutomatic = settings.object(forKey: "updatesAutomatically") as? Bool ?? true
        lastCheck = settings.object(forKey: "lastUpdateCheck") as? Date
    }

    /// Call once, when the app is up. `isBusy` says when it mustn't restart.
    public func start(isBusy: @escaping @MainActor () -> Bool = { false }) {
        self.isBusy = isBusy
        guard loop == nil else { return }
        if let text = try? String(contentsOf: folder.appending(path: "failed"), encoding: .utf8) {
            let parts = text.split(separator: "\n", maxSplits: 1).map(String.init)
            settings.set(parts.first, forKey: "failedUpdate")
            state = .failed(parts.count > 1 ? parts[1].trimmingCharacters(in: .whitespacesAndNewlines) : "The update couldn't be installed.")
            try? FileManager.default.removeItem(at: folder)
        } else if FileManager.default.fileExists(atPath: folder.path) {
            // Tells the script that this version works. It tidies up; so does
            // this, for when no script is left.
            FileManager.default.createFile(atPath: folder.appending(path: "started").path, contents: nil)
            let folder = folder
            Task.detached { try? await Task.sleep(for: .seconds(3)); try? FileManager.default.removeItem(at: folder) }
        }
        // Copies outside an app bundle, such as test runs, have no version.
        guard bundle.pathExtension == "app" else { return }
        wake(after: 8)
    }

    private func wake(after seconds: Double = 0) {
        loop?.cancel()
        loop = Task { [weak self] in
            try? await Task.sleep(for: .seconds(seconds))
            while !Task.isCancelled {
                guard let self else { return }
                await self.step()
                try? await Task.sleep(for: .seconds(60))
            }
        }
    }

    private func step() async {
        guard isAutomatic, !isLeaving else { return }
        if staged != nil {
            // Nobody is looking at it, so a restart interrupts nobody.
            if !isBusy(), !NSApp.isActive { install(opening: .back) }
        } else if lastCheck.map({ Date.now.timeIntervalSince($0) > Self.interval || $0 > .now }) ?? true {
            await look(isAsked: false)
        }
    }

    public func check() { Task { await look(isAsked: true) } }

    private func look(isAsked: Bool) async {
        switch state { case .checking, .downloading, .installing, .ready: return; default: break }
        let before = state
        state = .checking
        do {
            let release = try await source.latest()
            lastCheck = .now
            settings.set(lastCheck, forKey: "lastUpdateCheck")
            guard let release, release.version > current else { return state = .upToDate }
            // A version that failed here isn't tried again unasked.
            if !isAsked, settings.string(forKey: "failedUpdate") == release.version.description { return state = before }
            try canReplace()
            state = .downloading(release.version)
            staged = try await StagedUpdate.prepare(release, replacing: bundle, in: folder, hasInstaller: source.installer != nil)
            state = .ready(release.version)
        } catch {
            // Being offline isn't news unless somebody asked.
            let text = (error as? UpdateError ?? .failed(error.localizedDescription)).localizedDescription
            state = !isAsked && error as? UpdateError == .offline ? before : .failed(text)
        }
    }

    private func canReplace() throws {
        if bundle.path.contains("/AppTranslocation/") { throw UpdateError.moveFirst }
        if source.installer != nil {
            // The installer always puts the app there.
            guard bundle.deletingLastPathComponent().path == URL.homeDirectory.appending(path: "Applications").path else {
                throw UpdateError.failed("This copy wasn't set up by its installer. Install it once, and it can update itself.")
            }
            return
        }
        let manager = FileManager.default
        guard manager.isWritableFile(atPath: bundle.deletingLastPathComponent().path), manager.isWritableFile(atPath: bundle.path) else { throw UpdateError.cannotReplace }
    }

    /// Restarts into the new version now.
    public func installNow() {
        isWaiting = isBusy()
        if !isWaiting { install(opening: .front) }
    }

    private func install(opening: StagedUpdate.Opening) {
        guard let staged, !isLeaving else { return }
        do {
            let old = source.installer == nil ? try staged.swap(with: bundle) : nil
            do { try staged.finish(bundle, old: old, opening: opening, installer: source.installer) } catch {
                if old != nil { _ = try? staged.swap(with: bundle) }
                throw error
            }
            isLeaving = true
            state = .installing
            NSApp.terminate(nil)
            // Still here: something kept the app from quitting. The script
            // gives up by itself after two minutes.
            Task { [weak self] in
                try? await Task.sleep(for: .seconds(125))
                guard let self else { return }
                if let old { _ = renamex_np(old.path, self.bundle.path, UInt32(RENAME_SWAP)) }
                self.isLeaving = false
                self.state = .ready(staged.version)
            }
        } catch {
            self.staged = nil
            state = .failed(error.localizedDescription)
        }
    }

    /// Call when the app quits, so the next start is the new version.
    public func quit() {
        guard isAutomatic, !isLeaving, let staged else { return }
        isLeaving = true
        if source.installer == nil { _ = try? staged.swap(with: bundle) }
        else { try? staged.finish(bundle, old: nil, opening: .not, installer: source.installer) }
    }

    // MARK: - In words

    public var status: String {
        switch state {
        case .idle: lastCheck.map { "Last checked \($0.formatted(.relative(presentation: .named)))" } ?? "Not checked yet"
        case .checking: "Checking…"
        case .upToDate: "This is the newest version."
        case let .downloading(version): "Downloading version \(version)…"
        case let .ready(version):
            isWaiting ? "Version \(version) is ready. It can be installed when nothing is running."
                : isAutomatic ? "Version \(version) is ready. It installs when you're not using the app." : "Version \(version) is ready."
        case .installing: "Restarting…"
        case let .failed(why): why
        }
    }

    public var isWorking: Bool {
        switch state { case .checking, .downloading, .installing: true; default: false }
    }

    public var isReady: Bool { if case .ready = state { true } else { false } }
}

private extension Bundle {
    /// Whether this Mac can run it.
    var preflightArchitecture: Bool {
        #if arch(arm64)
        let mine = NSBundleExecutableArchitectureARM64
        #else
        let mine = NSBundleExecutableArchitectureX86_64
        #endif
        return executableArchitectures?.contains { $0.intValue == mine } == true
    }
}

extension UpdateSource {
    /// What downloads for only this kind of Mac are called.
    public static var thisMac: String {
        #if arch(arm64)
        "arm64"
        #else
        "intel"
        #endif
    }
}

extension Bundle {
    /// Whether this copy runs on Intel and Apple Silicon.
    public var isUniversal: Bool { (executableArchitectures?.count ?? 2) > 1 }
}
