import Foundation

/// A renderer, as `flock-render renderers --json` describes it.
public struct Renderer: Codable, Identifiable, Hashable, Sendable {
    public struct Option: Codable, Hashable, Identifiable, Sendable {
        public var key: String, label: String
        public var required: Bool?, hint: String?, defaults: [String: String]?
        public var id: String { key }

        public func preset(for format: String) -> String? { defaults?[format] ?? defaults?[""] }
    }
    public var id: String, name: String, files: [String], kind: String
    public var options: [Option]?, formats: [String]?, chunk: Int?, note: String?, path: String?

    public var savesItself: Bool { kind == "project" }
    /// One scene file holds one frame.
    public var isStill: Bool { kind == "still" }
    public func opens(_ file: URL) -> Bool { files.contains(file.pathExtension.lowercased()) }
}

/// What `flock-render info` finds in a project.
public struct Facts: Codable, Sendable {
    public var renderer: String, first: Int?, last: Int?, choices: [String: [String]]?
}

/// One line that `flock-render --json` prints.
public struct Event: Codable, Sendable {
    public var event: String
    public var worker: String?, version: String?, first: Int?, last: Int?
    public var total: Int?, done: Int?, files: [String]?, seconds: Double?, message: String?
}

/// One render: what to do, and how far it is.
public struct Job: Codable, Identifiable, Sendable {
    public enum State: String, Codable, Sendable { case waiting, rendering, stopped, failed, finished }
    public struct Problem: Codable, Hashable, Sendable {
        public var first: Int, last: Int, worker: String, message: String
        public init(first: Int, last: Int, worker: String, message: String) { (self.first, self.last, self.worker, self.message) = (first, last, worker, message) }
    }

    public var id = UUID()
    public var project: URL, output: URL
    public var renderer: String
    public var first = 1, last = 1
    public var format: String?
    public var options: [String: String] = [:]
    public var hosts: [String] = []
    public var usesThisMac = true, processes = 1
    public var chunk: Int?
    /// Sends the project's whole folder to the other computers.
    public var sendsFolder = false

    public var state = State.waiting
    /// The picture of each finished frame, relative to the output folder.
    public var pictures: [Int: String] = [:]
    public var problems: [Problem] = []
    /// Why it isn't finished.
    public var note: String?
    public var seconds: Double = 0
    public var started: Date?

    public init(project: URL, output: URL, renderer: String) { (self.project, self.output, self.renderer) = (project, output, renderer) }

    public var name: String { project.deletingPathExtension().lastPathComponent }
    public var total: Int { last - first + 1 }
    public var progress: Double { state == .finished ? 1 : Double(pictures.count) / Double(max(total, 1)) }
    public func picture(_ frame: Int) -> URL? { pictures[frame].map { output.appending(path: $0) } }

    public var arguments: [String] {
        var list = ["render", "--json", "--project", project.path, "--output", output.path, "--frames", "\(first):\(last)", "--renderer", renderer]
        if let format { list += ["--format", format] }
        for (key, value) in options.sorted(by: { $0.key < $1.key }) where !value.isEmpty { list += ["--set", "\(key)=\(value)"] }
        if let chunk { list += ["--chunk", "\(chunk)"] }
        if !hosts.isEmpty {
            list += ["--ssh", hosts.joined(separator: ",")]
            if !usesThisMac { list.append("--no-local") }
            if sendsFolder { list += ["--folder", project.deletingLastPathComponent().path] } else if renderer == "blender" { list.append("--pack") }
        }
        if processes > 1 { list += ["--local-workers", "\(processes)"] }
        // Goes on where it stopped; in a new folder this changes nothing.
        list.append("--resume")
        return list
    }

    /// Notes what the engine says. Frames that are there already from an
    /// earlier run are found by their names.
    public mutating func take(_ event: Event) {
        let first = event.first ?? 0, last = event.last ?? 0
        switch event.event {
        case "job":
            if let done = event.done, done > pictures.count { findPictures() }
        case "saved":
            guard first <= last, first >= self.first, last <= self.last else { return }
            let files = event.files ?? []
            for frame in first...last {
                pictures[frame] = files.first { Self.number(of: $0) == frame } ?? files.first ?? ""
            }
            problems.removeAll { $0.first >= first && $0.last <= last }
        case "failed":
            let problem = Problem(first: first, last: last, worker: event.worker ?? "", message: event.message ?? "")
            // A group that failed is tried again frame by frame.
            problems.removeAll { $0.first == problem.first && $0.last == problem.last || first >= $0.first && last <= $0.last }
            problems.append(problem)
        case "warning":
            note = event.message
        default: break
        }
    }

    public mutating func findPictures() {
        let names = (try? FileManager.default.contentsOfDirectory(atPath: output.path)) ?? []
        for name in names.sorted() where !name.hasPrefix(".") {
            guard let frame = Self.number(of: name), frame >= first, frame <= last, pictures[frame] == nil else { continue }
            pictures[frame] = name
        }
    }

    /// The frame number at the end of a file's name.
    public static func number(of file: String) -> Int? {
        let stem = (file as NSString).lastPathComponent.split(separator: ".").dropLast().joined(separator: ".")
        return Int(String(stem.reversed().prefix { $0.isASCII && $0.isNumber }.reversed()))
    }

    /// A folder beside the project that no earlier render has used.
    public static func outputFolder(for project: URL, among existing: (URL) -> Bool) -> URL {
        let folder = project.deletingLastPathComponent().appending(path: "Flock Renders"), name = project.deletingPathExtension().lastPathComponent
        for number in 1... {
            let candidate = folder.appending(path: number == 1 ? name : "\(name) \(number)")
            if !existing(candidate) { return candidate }
        }
        return folder
    }
}

/// Splits a stream of bytes into lines, whatever pieces it arrives in.
public struct Lines: Sendable {
    private var rest = Data()
    public init() {}
    public mutating func add(_ data: Data) -> [Data] {
        rest.append(data)
        var lines: [Data] = []
        while let end = rest.firstIndex(of: 10) {
            lines.append(Data(rest[rest.startIndex..<end]))
            rest = Data(rest[rest.index(after: end)...])
        }
        return lines
    }
}
