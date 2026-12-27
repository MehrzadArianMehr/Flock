import FlockCore
import Foundation

nonisolated(unsafe) var passed = 0, failed = 0
func expect(_ condition: Bool, _ what: String) {
    if condition { passed += 1 } else { failed += 1; print("FAILED: \(what)") }
}

@main struct Check {
    static func main() async throws {
        lines(); events(); arguments(); folders()
        try await engine()
        try await UpdateCheck().run()
        print("\(passed) passed, \(failed) failed")
        exit(failed == 0 ? 0 : 1)
    }

    static func lines() {
        var lines = Lines()
        expect(lines.add(Data("ab".utf8)).isEmpty, "half a line waits")
        expect(lines.add(Data("c\nd\ne".utf8)) == [Data("abc".utf8), Data("d".utf8)], "lines come whole")
        expect(lines.add(Data("\n".utf8)) == [Data("e".utf8)], "the rest follows")
    }

    static func event(_ text: String) -> Event { try! JSONDecoder().decode(Event.self, from: Data(text.utf8)) }

    static func events() {
        var job = Job(project: URL(filePath: "/x/a.blend"), output: URL(filePath: "/x/out"), renderer: "blender")
        job.last = 10
        job.take(event(#"{"event":"saved","first":1,"last":2,"files":["frame_0001.png","frame_0002.png"],"seconds":2}"#))
        expect(job.pictures == [1: "frame_0001.png", 2: "frame_0002.png"], "each frame has its picture")
        expect(job.progress == 0.2, "a fifth is done")
        job.take(event(#"{"event":"failed","worker":"pc","first":3,"last":6,"message":"no memory"}"#))
        job.take(event(#"{"event":"failed","worker":"pc","first":4,"last":4,"message":"no memory"}"#))
        expect(job.problems.count == 1 && job.problems[0].first == 4, "the single frame replaces its group")
        job.take(event(#"{"event":"saved","first":4,"last":4,"files":["beauty_0004.exr","depth_0004.exr"]}"#))
        expect(job.problems.isEmpty && job.pictures[4] == "beauty_0004.exr", "a second try clears the problem")
        job.take(event(#"{"event":"saved","first":0,"last":99,"files":[]}"#))
        expect(job.pictures.count == 3, "frames outside the job are ignored")
        expect(Job.number(of: "sub/v2.beauty.0012.exr") == 12 && Job.number(of: "beauty.exr") == nil, "frame numbers from names")
        let copy = try? JSONDecoder().decode(Job.self, from: JSONEncoder().encode(job))
        expect(copy?.pictures == job.pictures && copy?.id == job.id, "a job survives saving")
    }

    static func arguments() {
        var job = Job(project: URL(filePath: "/x y/a.blend"), output: URL(filePath: "/out"), renderer: "blender")
        job.first = 5; job.last = 9; job.format = "exr"; job.options = ["scene": "Shot = 1", "engine": ""]
        expect(job.arguments == ["render", "--json", "--project", "/x y/a.blend", "--output", "/out", "--frames", "5:9", "--renderer", "blender", "--format", "exr", "--set", "scene=Shot = 1", "--resume"], "arguments for this Mac")
        job.hosts = ["pc", "mini"]; job.usesThisMac = false
        expect(job.arguments.contains("--pack") && job.arguments.contains("pc,mini") && job.arguments.contains("--no-local"), "Blender projects are packed for others")
        job.sendsFolder = true
        expect(!job.arguments.contains("--pack") && job.arguments.contains("/x y"), "or go with their folder")
    }

    static func folders() {
        let project = URL(filePath: "/x/a.blend")
        expect(Job.outputFolder(for: project) { _ in false }.path == "/x/Flock Renders/a", "a folder named after the project")
        expect(Job.outputFolder(for: project) { $0.lastPathComponent != "a 3" }.path == "/x/Flock Renders/a 3", "a new one for each render")
    }

    /// The real flock-render, with a small script in Blender's place.
    static func engine() async throws {
        let folder = FileManager.default.temporaryDirectory.appending(path: "flock-check-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
        let script = """
        #!/bin/bash
        [ "$1" = --version ] && { echo "Blender 4.5.14"; exit 0; }
        while [ $# -gt 0 ]; do case "$1" in -o) out="$2";; -s) n="$2";; esac; shift; done
        [ "$n" = 3 ] && { echo "out of memory"; exit 1; }
        [ "$n" -gt 90 ] && sleep 30
        printf %s '\(png)' | base64 -D > "${out/\\#\\#\\#\\#/$(printf %04d $n)}.png"
        """
        let blender = folder.appending(path: "blender")
        try script.write(to: blender, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: blender.path)
        let engine = Engine(tool: Engine.bundled.tool, path: folder.path + ":/usr/bin:/bin")
        let renderers = try await engine.renderers()
        expect(renderers.count >= 17 && renderers.first { $0.id == "blender" }?.path == blender.path, "the renderers and where they are")

        var job = Job(project: folder.appending(path: "a.blend"), output: folder.appending(path: "out"), renderer: "blender")
        try Data("x".utf8).write(to: job.project)
        job.last = 4
        var said = ""
        do {
            for try await line in engine.stream(job.arguments, handle: { _ in }) { job.take(try JSONDecoder().decode(Event.self, from: line)) }
        } catch { said = error.localizedDescription }
        expect(Set(job.pictures.keys) == [1, 2, 4], "the good frames are there: \(job.pictures)")
        expect(job.problems.count == 1 && job.problems[0].message.contains("out of memory"), "the bad one says why")
        expect(said.contains("1 of 4 frames are missing"), "and the end says so too: \(said)")
        var again = Job(project: job.project, output: job.output, renderer: "blender")
        again.last = 2
        for try await line in engine.stream(again.arguments, handle: { _ in }) { again.take(try JSONDecoder().decode(Event.self, from: line)) }
        expect(again.pictures.count == 2, "finished frames are found again")

        job.first = 91; job.last = 92; job.output = folder.appending(path: "out2")
        let start = Date()
        var process: Process?
        let stream = engine.stream(job.arguments) { process = $0 }
        do {
            for try await line in stream where String(decoding: line, as: UTF8.self).contains("started") { process?.interrupt() }
        } catch { said = error.localizedDescription }
        expect(said.contains("stopped") && Date().timeIntervalSince(start) < 15, "stopping stops: \(said)")
    }
}
