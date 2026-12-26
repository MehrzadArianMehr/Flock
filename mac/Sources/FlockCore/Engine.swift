import Foundation

/// Runs flock-render, which does the actual work.
public struct Engine: Sendable {
    public var tool: URL
    /// Set only by checks, to put stand-ins in the renderers' place.
    public var path: String?

    public init(tool: URL, path: String? = nil) { (self.tool, self.path) = (tool, path) }

    /// The copy inside the app, or the one a developer has just built.
    public static let bundled: Engine = {
        let inside = Bundle.main.bundleURL.appending(path: "Contents/MacOS/flock-render")
        #if DEBUG
        if !FileManager.default.isExecutableFile(atPath: inside.path) {
            return Engine(tool: URL(fileURLWithPath: #filePath).appending(path: "../../../../dist/flock-render").standardizedFileURL)
        }
        #endif
        return Engine(tool: inside)
    }()

    public struct Failure: LocalizedError, Sendable {
        public var text: String
        public var errorDescription: String? { text }
    }

    private func process(_ arguments: [String]) -> Process {
        let process = Process()
        process.executableURL = tool
        process.arguments = arguments
        var environment = ProcessInfo.processInfo.environment
        // An app from the Finder doesn't see what a terminal sees.
        environment["PATH"] = path ?? ((environment["PATH"] ?? "/usr/bin:/bin") + ":/opt/homebrew/bin:/usr/local/bin")
        process.environment = environment
        process.standardInput = FileHandle.nullDevice
        return process
    }

    /// Runs a short command and gives back what it prints.
    public func ask(_ arguments: [String]) async throws -> Data {
        var collected = Data()
        for try await line in stream(arguments, handle: { _ in }) { collected.append(line); collected.append(10) }
        return collected
    }

    public func renderers() async throws -> [Renderer] { try JSONDecoder().decode([Renderer].self, from: await ask(["renderers", "--json"])) }
    public func facts(_ project: URL) async throws -> Facts { try JSONDecoder().decode(Facts.self, from: await ask(["info", "--project", project.path])) }

    /// Prints lines until the program ends; throws with its message when it
    /// fails. `handle` gives the running program, to interrupt it.
    public func stream(_ arguments: [String], handle: (Process) -> Void) -> AsyncThrowingStream<Data, Error> {
        let process = process(arguments), output = Pipe(), errors = Pipe()
        process.standardOutput = output
        process.standardError = errors
        let box = Box(process)
        let stream = AsyncThrowingStream<Data, Error> { continuation in
            let queue = DispatchQueue(label: "flock.engine")
            // Everything below runs on this queue, one piece at a time.
            let state = State()
            let finish: @Sendable () -> Void = {
                guard state.outputEnded, state.errorsEnded, state.ended, !state.done else { return }
                state.done = true
                let text = String(decoding: state.message, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                if box.process.terminationStatus == 0 { continuation.finish() } else {
                    continuation.finish(throwing: Failure(text: text.isEmpty ? "flock-render ended unexpectedly." : text))
                }
            }
            output.fileHandleForReading.readabilityHandler = { file in
                let data = file.availableData
                if data.isEmpty { file.readabilityHandler = nil }
                queue.async {
                    if data.isEmpty { state.outputEnded = true; finish() }
                    for line in state.lines.add(data) where !line.isEmpty { continuation.yield(line) }
                }
            }
            errors.fileHandleForReading.readabilityHandler = { file in
                let data = file.availableData
                if data.isEmpty { file.readabilityHandler = nil }
                queue.async {
                    state.message.append(data)
                    if state.message.count > 16_384 { state.message = Data(state.message.suffix(16_384)) }
                    if data.isEmpty { state.errorsEnded = true; finish() }
                }
            }
            process.terminationHandler = { _ in queue.async { state.ended = true; finish() } }
            // Whoever stops listening also stops the render.
            continuation.onTermination = { reason in
                if case .cancelled = reason, box.process.isRunning { box.process.interrupt() }
            }
            do { try process.run() } catch {
                output.fileHandleForReading.readabilityHandler = nil
                errors.fileHandleForReading.readabilityHandler = nil
                continuation.finish(throwing: error)
            }
        }
        handle(process)
        return stream
    }

    private final class Box: @unchecked Sendable { let process: Process; init(_ process: Process) { self.process = process } }
    private final class State: @unchecked Sendable {
        var lines = Lines(), message = Data(), outputEnded = false, errorsEnded = false, ended = false, done = false
    }
}
