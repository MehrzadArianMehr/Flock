import FlockCore
import SwiftUI

enum Page: Hashable { case new, job(UUID), renderers, computers, settings }

/// Another computer, under the name SSH knows it by.
struct Host: Codable, Identifiable, Hashable {
    enum Status: Codable, Hashable { case unknown, asking, ready(String), trouble(String) }
    var name: String
    var isUsed = true
    var status = Status.unknown
    var id: String { name }
}

/// A computer that takes part in the current render.
struct Member: Identifiable, Hashable {
    var name: String, version = "", first: Int?, last: Int?, saved = 0, trouble: String?
    var id: String { name }
    init(name: String) { self.name = name }
}

/// What the form for a new render holds.
struct Draft {
    var project: URL
    var renderer: Renderer
    var first = 1, last = 1
    var format: String?
    var options: [String: String] = [:]
    var choices: [String: [String]] = [:]
    var output: URL
    var usesThisMac = true, processes = 1, chunk = 0, sendsFolder = false
    var isReading = false, problem: String?

    /// Why it can't start yet.
    @MainActor func missing(_ hosts: [Host]) -> String? {
        if renderer.path == nil, usesThisMac { return "\(renderer.name) isn't on this Mac." }
        if last < first { return "The last frame comes before the first." }
        if let option = (renderer.options ?? []).first(where: { $0.required == true && (options[$0.key] ?? "").isEmpty && $0.preset(for: format ?? "") == nil }) {
            return "\(option.label) is still empty."
        }
        if !usesThisMac, !hosts.contains(where: \.isUsed) { return "Choose at least one computer." }
        return nil
    }
}

@MainActor @Observable final class Studio {
    private struct Saved: Codable { var jobs: [Job], hosts: [Host] }

    var page: Page? = .new
    var renderers: [Renderer] = []
    var jobs: [Job] = []
    var hosts: [Host] = []
    var draft: Draft?
    var notice: String?
    /// The computers in the running render, and since when it runs.
    private(set) var members: [Member] = []
    private(set) var since: Date?
    private(set) var savedNow = 0

    private let engine = Engine.bundled
    private var process: Process?
    private var activity: NSObjectProtocol?
    private var isStarted = false

    static let home: URL = {
        if let folder = ProcessInfo.processInfo.environment["FLOCK_HOME"] { return URL(filePath: folder) }
        return URL.applicationSupportDirectory.appending(path: "Flock")
    }()
    private var file: URL { Self.home.appending(path: "studio.json") }

    var running: Job? { jobs.first { $0.state == .rendering } }
    func job(_ id: UUID) -> Job? { jobs.first { $0.id == id } }
    func renderer(_ id: String) -> Renderer? { renderers.first { $0.id == id } }

    func start() {
        guard !isStarted else { return }
        isStarted = true
        if let data = try? Data(contentsOf: file) {
            if let saved = try? JSONDecoder().decode(Saved.self, from: data) {
                (jobs, hosts) = (saved.jobs, saved.hosts)
            } else {
                // Never write over a list that can't be read.
                try? FileManager.default.copyItem(at: file, to: Self.home.appending(path: "studio-\(Int(Date().timeIntervalSince1970)).json"))
                notice = "Flock couldn't read its list of renders, and starts a new one. The old list was kept in \(Self.home.path)."
            }
        }
        for index in jobs.indices where jobs[index].state == .rendering || jobs[index].state == .waiting { jobs[index].state = .stopped }
        for index in hosts.indices where hosts[index].status == .asking { hosts[index].status = .unknown }
        Task { await findRenderers() }
    }

    func findRenderers() async {
        do { renderers = try await engine.renderers() } catch { notice = error.localizedDescription }
    }

    private func save() {
        do {
            try FileManager.default.createDirectory(at: Self.home, withIntermediateDirectories: true)
            try JSONEncoder().encode(Saved(jobs: jobs, hosts: hosts)).write(to: file, options: .atomic)
        } catch { notice = "Flock couldn't save its list: \(error.localizedDescription)" }
    }

    // MARK: A new render

    func chooseProject() {
        let panel = NSOpenPanel()
        panel.message = "Choose a project or scene to render."
        if panel.runModal() == .OK, let url = panel.url { open(url) }
    }

    func open(_ url: URL) {
        page = .new
        guard let renderer = renderers.last(where: { $0.opens(url) && $0.path != nil }) ?? renderers.last(where: { $0.opens(url) }) else {
            notice = "Flock knows no renderer for .\(url.pathExtension) files. You can add one under Renderers."
            return
        }
        var new = Draft(project: url, renderer: renderer, output: freeFolder(url))
        new.format = renderer.formats?.first
        new.usesThisMac = renderer.path != nil || renderer.savesItself
        if renderer.isStill, let number = Job.number(of: url.lastPathComponent) { (new.first, new.last) = (number, number) }
        new.isReading = true
        draft = new
        Task {
            let result: Result<Facts, Error>
            do { result = .success(try await engine.facts(url)) } catch { result = .failure(error) }
            guard draft?.project == url else { return }
            draft?.isReading = false
            switch result {
            case .success(let facts):
                if let first = facts.first, let last = facts.last, last >= first { draft?.first = first; draft?.last = last }
                draft?.choices = facts.choices ?? [:]
            case .failure(let error): draft?.problem = error.localizedDescription
            }
        }
    }

    private func freeFolder(_ project: URL) -> URL {
        Job.outputFolder(for: project) { folder in jobs.contains { $0.output.path == folder.path } || FileManager.default.fileExists(atPath: folder.path) }
    }

    func submit() {
        guard let draft, draft.missing(hosts) == nil else { return }
        var job = Job(project: draft.project, output: draft.output, renderer: draft.renderer.id)
        (job.first, job.last, job.format) = (draft.first, draft.last, draft.format)
        job.options = draft.options.filter { !$0.value.isEmpty }
        job.usesThisMac = draft.usesThisMac
        job.processes = draft.usesThisMac ? draft.processes : 1
        if draft.chunk > 0, !draft.renderer.isStill, !draft.renderer.savesItself { job.chunk = draft.chunk }
        if !draft.renderer.savesItself { job.hosts = hosts.filter(\.isUsed).map(\.name) }
        job.sendsFolder = draft.sendsFolder && !job.hosts.isEmpty
        jobs.insert(job, at: 0)
        self.draft = nil
        page = .job(job.id)
        save()
        next()
    }

    // MARK: Rendering, one project at a time

    func resume(_ id: UUID) {
        guard let index = jobs.firstIndex(where: { $0.id == id }), jobs[index].state != .rendering else { return }
        jobs[index].state = .waiting
        jobs[index].problems = []
        jobs[index].note = nil
        save()
        next()
    }

    func stop(_ id: UUID) {
        guard let index = jobs.firstIndex(where: { $0.id == id }) else { return }
        if jobs[index].state == .rendering { jobs[index].note = "Stopping…"; process?.interrupt() }
        else if jobs[index].state == .waiting { jobs[index].state = .stopped; save() }
    }

    func forget(_ id: UUID) {
        guard job(id)?.state != .rendering else { return }
        jobs.removeAll { $0.id == id }
        if page == .job(id) { page = .new }
        save()
    }

    private func next() {
        // The one that has waited longest is at the end.
        guard running == nil, let index = jobs.lastIndex(where: { $0.state == .waiting }) else { return }
        let id = jobs[index].id
        jobs[index].state = .rendering
        jobs[index].started = .now
        (members, savedNow, since) = ([], 0, .now)
        activity = ProcessInfo.processInfo.beginActivity(options: [.userInitiated, .idleSystemSleepDisabled], reason: "Rendering")
        save()
        let stream = engine.stream(jobs[index].arguments) { process = $0 }
        Task {
            var failure: String?
            do {
                for try await line in stream {
                    if let event = try? JSONDecoder().decode(Event.self, from: line) { take(event, for: id) }
                }
            } catch { failure = error.localizedDescription }
            finish(id, failure)
        }
    }

    private func take(_ event: Event, for id: UUID) {
        guard let index = jobs.firstIndex(where: { $0.id == id }) else { return }
        let wasStopping = jobs[index].note == "Stopping…"
        jobs[index].take(event)
        if wasStopping { jobs[index].note = "Stopping…" }
        if let name = event.worker {
            let place = members.firstIndex { $0.name == name } ?? { members.append(Member(name: name)); return members.count - 1 }()
            switch event.event {
            case "ready": members[place].version = event.version ?? ""
            case "started": (members[place].first, members[place].last) = (event.first, event.last)
            case "saved":
                let count = (event.last ?? 0) - (event.first ?? 0) + 1
                members[place].saved += count
                savedNow += count
                (members[place].first, members[place].last) = (nil, nil)
            case "failed": (members[place].first, members[place].last) = (nil, nil)
            case "unavailable": members[place].trouble = event.message; (members[place].first, members[place].last) = (nil, nil)
            default: break
            }
        }
        if event.event == "saved" { save() }
        NSApp.dockTile.badgeLabel = jobs[index].progress.formatted(.percent.precision(.fractionLength(0)))
    }

    private func finish(_ id: UUID, _ failure: String?) {
        if let index = jobs.firstIndex(where: { $0.id == id }) {
            let wasStopped = jobs[index].note == "Stopping…"
            jobs[index].seconds += Date().timeIntervalSince(since ?? .now)
            jobs[index].state = failure == nil ? .finished : wasStopped ? .stopped : .failed
            if wasStopped { jobs[index].note = nil } else if let failure { jobs[index].note = Self.short(failure) }
            if failure == nil, renderer(jobs[index].renderer)?.savesItself != true { jobs[index].findPictures() }
        }
        (process, since) = (nil, nil)
        for index in members.indices { (members[index].first, members[index].last) = (nil, nil) }
        if let activity { ProcessInfo.processInfo.endActivity(activity) }
        activity = nil
        NSApp.dockTile.badgeLabel = nil
        NSApp.requestUserAttention(.informationalRequest)
        save()
        next()
    }

    /// The last line is the engine's own; what came before was shown as events.
    private static func short(_ text: String) -> String {
        guard let line = text.split(separator: "\n").last.map(String.init) else { return text }
        // The app has a button for what the command line does with a flag.
        let last = line.replacing(", and --resume goes on from there", with: "").replacing("go on with --resume, or choose", with: "choose")
        return last.prefix(1).uppercased() + last.dropFirst()
    }

    var timeLeft: Double? {
        guard let since, savedNow > 0, let job = running else { return nil }
        return Date().timeIntervalSince(since) / Double(savedNow) * Double(job.total - job.pictures.count)
    }

    /// Stops the renderer and waits for it, so that nothing is left behind.
    func quit() async {
        guard let id = running?.id else { return }
        for index in jobs.indices where jobs[index].state == .waiting { jobs[index].state = .stopped }
        stop(id)
        for _ in 0..<120 where process?.isRunning == true { try? await Task.sleep(for: .milliseconds(100)) }
    }

    // MARK: Computers

    static func isName(_ name: String) -> Bool { name.wholeMatch(of: /([A-Za-z0-9_.\-]+@)?[A-Za-z0-9][A-Za-z0-9_.\-]*/) != nil }

    func add(host name: String) {
        guard Self.isName(name), !hosts.contains(where: { $0.name == name }) else { return }
        hosts.append(Host(name: name))
        save()
    }

    func use(_ host: Host, _ isUsed: Bool) {
        guard let index = hosts.firstIndex(where: { $0.id == host.id }) else { return }
        hosts[index].isUsed = isUsed
        save()
    }

    func remove(_ host: Host) { hosts.removeAll { $0.id == host.id }; save() }

    func ask(_ host: Host, for renderer: Renderer) {
        guard let index = hosts.firstIndex(where: { $0.id == host.id }), hosts[index].status != .asking else { return }
        hosts[index].status = .asking
        Task {
            var status = Host.Status.trouble("It didn't answer.")
            do {
                // The reason for a no arrives as an event, before the command fails.
                for try await line in engine.stream(["check", "--json", "--renderer", renderer.id, "--ssh", host.name], handle: { _ in }) {
                    guard let event = try? JSONDecoder().decode(Event.self, from: line) else { continue }
                    status = event.event == "ready" ? .ready(event.version ?? renderer.name) : .trouble(event.message ?? "It can't help.")
                }
            } catch {}
            if let index = hosts.firstIndex(where: { $0.id == host.id }) { hosts[index].status = status; save() }
        }
    }
}
