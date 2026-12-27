import FlockCore
import SwiftUI

/// A card with a title and rows, as on every page of the form.
private struct Group27<Content: View>: View {
    let title: String
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: Measure.tight) {
            Text(title).font(.heading).padding(.leading, 4)
            VStack(alignment: .leading, spacing: Measure.gap) { content }.padding(16).frame(maxWidth: .infinity, alignment: .leading).card()
        }
    }
}

private struct Row<Content: View>: View {
    let label: String
    @ViewBuilder let content: Content

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Measure.gap) {
            Text(label).foregroundStyle(.secondary).frame(width: 130, alignment: .trailing)
            content
            Spacer(minLength: 0)
        }
    }
}

// MARK: - New render

struct NewRender: View {
    @Environment(Studio.self) private var studio

    var body: some View {
        if let draft = Binding(Bindable(studio).draft) { Form27(draft: draft) }
    }

    private struct Form27: View {
        @Environment(Studio.self) private var studio
        @Binding var draft: Draft

        var body: some View {
            ScrollView {
                VStack(alignment: .leading, spacing: Measure.group) {
                    header
                    if let problem = draft.problem { Label(problem, systemImage: "exclamationmark.triangle.fill").foregroundStyle(Look.coral).textSelection(.enabled) }
                    Group27(title: "Frames") {
                        if draft.renderer.savesItself { Text(draft.renderer.note ?? "").foregroundStyle(.secondary) }
                        Row(label: "From") {
                            TextField("From", value: $draft.first, format: .number.grouping(.never)).frame(width: 80)
                            Text("to").foregroundStyle(.secondary)
                            TextField("To", value: $draft.last, format: .number.grouping(.never)).frame(width: 80)
                            if draft.isReading { ProgressView().controlSize(.small) } else if draft.last >= draft.first { Text((draft.last - draft.first + 1).frames).foregroundStyle(.secondary) }
                        }
                        if let formats = draft.renderer.formats, !formats.isEmpty {
                            Row(label: "Pictures") {
                                Picker("Pictures", selection: $draft.format) { ForEach(formats, id: \.self) { Text($0.uppercased()).tag(String?.some($0)) } }.fixedSize()
                            }
                        }
                        ForEach(draft.renderer.options ?? []) { option in Row(label: option.label) { field(option) } }
                        Row(label: "Save in") {
                            Text((draft.output.path as NSString).abbreviatingWithTildeInPath).lineLimit(1).truncationMode(.middle).help(draft.output.path)
                            Button("Choose…") { chooseFolder() }
                        }
                    }
                    Group27(title: "Computers") {
                        Row(label: "This Mac") {
                            Toggle("This Mac", isOn: $draft.usesThisMac).toggleStyle(.switch).disabled(draft.renderer.savesItself)
                            if draft.usesThisMac, !draft.renderer.savesItself {
                                Picker("At once", selection: $draft.processes) { ForEach(1...4, id: \.self) { Text($0 == 1 ? "One at a time" : "\($0) at once").tag($0) } }.fixedSize()
                            }
                        }
                        if !draft.renderer.savesItself {
                            ForEach(studio.hosts) { host in
                                Row(label: host.name) { Toggle(host.name, isOn: Binding(get: { host.isUsed }, set: { studio.use(host, $0) })).toggleStyle(.switch) }
                            }
                            if studio.hosts.isEmpty {
                                Row(label: "Others") { Button("Add a Computer…") { studio.page = .computers } }
                            } else if studio.hosts.contains(where: \.isUsed) {
                                Row(label: "Send") {
                                    Picker("Send", selection: $draft.sendsFolder) {
                                        Text(draft.renderer.id == "blender" ? "A copy with everything packed in" : "Only the project file").tag(false)
                                        Text("The whole project folder").tag(true)
                                    }
                                    .fixedSize()
                                }
                            }
                            if !draft.renderer.isStill {
                                Row(label: "Each launch") {
                                    Text(draft.chunk == 0 ? "As many frames as fit" : draft.chunk.frames).monospacedDigit()
                                    Stepper("Frames per launch", value: $draft.chunk, in: 0...200)
                                        .help("Flock finds a good number itself. More frames per launch save the renderer's starting time, fewer spread better over many computers.")
                                }
                            }
                        }
                    }
                }
                .labelsHidden().textFieldStyle(.roundedBorder)
                .padding(Measure.margin)
            }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                HStack {
                    if let missing = draft.missing(studio.hosts) { Text(missing).foregroundStyle(.secondary) }
                    Spacer()
                    Button("Cancel") { studio.draft = nil }.buttonStyle(PillButton())
                    Button("Render") { studio.submit() }.buttonStyle(PillButton(isMain: true)).keyboardShortcut(.defaultAction).disabled(draft.missing(studio.hosts) != nil || draft.isReading)
                }
                .padding(.horizontal, Measure.margin).padding(.vertical, Measure.gap)
                .background { Look.bar.overlay(alignment: .top) { Rectangle().fill(.black.opacity(0.1)).frame(height: 1) }.ignoresSafeArea() }
            }
            .pane(Look.paper)
            .navigationTitle("New Render")
        }

        private var header: some View {
            HStack(spacing: Measure.gap) {
                Image(nsImage: NSWorkspace.shared.icon(forFile: draft.project.path)).resizable().frame(width: 56, height: 56).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(draft.project.lastPathComponent).font(.display).lineLimit(1).truncationMode(.middle)
                    Text(draft.renderer.name).foregroundStyle(.secondary)
                }
                Spacer(minLength: 0)
                Image(nsImage: Look.bird).resizable().scaledToFit().frame(width: 92, height: 72).shadow(color: .black.opacity(0.25), radius: 8, y: 8).accessibilityHidden(true)
            }
        }

        @ViewBuilder private func field(_ option: Renderer.Option) -> some View {
            let value = Binding(get: { draft.options[option.key] ?? "" }, set: { draft.options[option.key] = $0 })
            let choices = draft.choices[option.key] ?? []
            if option.key == "scene" || option.key == "node", choices.count > 1 {
                Picker(option.label, selection: value) {
                    Text(option.hint ?? "The project's own").tag("")
                    ForEach(choices, id: \.self) { Text($0).tag($0) }
                }
                .fixedSize()
            } else {
                TextField(option.label, text: value, prompt: Text(option.preset(for: draft.format ?? "") ?? option.hint ?? "")).frame(maxWidth: 300)
                if option.required == true, option.preset(for: draft.format ?? "") == nil, value.wrappedValue.isEmpty { Text("needed").font(.caption).foregroundStyle(Look.coral) }
            }
        }

        private func chooseFolder() {
            let panel = NSOpenPanel()
            (panel.canChooseFiles, panel.canChooseDirectories, panel.canCreateDirectories) = (false, true, true)
            panel.prompt = "Save Here"
            if panel.runModal() == .OK, let url = panel.url { draft.output = url }
        }
    }
}

// MARK: - Renderers

struct RenderersPage: View {
    @Environment(Studio.self) private var studio

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Measure.group) {
                grid("On this Mac", studio.renderers.filter { $0.path != nil })
                grid("Also supported", studio.renderers.filter { $0.path == nil })
                HStack(spacing: Measure.gap) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Another renderer").fontWeight(.semibold)
                        Text("Anything with a command line can join. Describe it in Flock's list of renderers.").foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Edit List") { editList() }.buttonStyle(PillButton())
                    Button("Look Again") { Task { await studio.findRenderers() } }.buttonStyle(PillButton())
                }
                .padding(16).card()
            }
            .padding(Measure.margin)
        }
        .pane(Look.paper)
        .navigationTitle("Renderers")
        .navigationSubtitle("\(studio.renderers.filter { $0.path != nil }.count) of \(studio.renderers.count) on this Mac")
    }

    @ViewBuilder private func grid(_ title: String, _ list: [Renderer]) -> some View {
        if !list.isEmpty {
            VStack(alignment: .leading, spacing: Measure.gap) {
                Text(title).font(.heading).padding(.leading, 4)
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 230), spacing: Measure.gap)], spacing: Measure.gap) { ForEach(list) { card($0) } }
            }
        }
    }

    private func card(_ renderer: Renderer) -> some View {
        HStack(spacing: Measure.gap) {
            icon(renderer).frame(width: 40, height: 40)
            VStack(alignment: .leading, spacing: 2) {
                Text(renderer.name).fontWeight(.semibold).lineLimit(1)
                Text(renderer.files.map { ".\($0)" }.joined(separator: " ")).font(.caption).foregroundStyle(.secondary).lineLimit(1)
            }
            Spacer(minLength: 0)
        }
        .padding(Measure.gap).card()
        .help([renderer.path, renderer.note].compactMap { $0 }.joined(separator: "\n"))
    }

    @ViewBuilder private func icon(_ renderer: Renderer) -> some View {
        if let app = renderer.path.flatMap(Self.app) { Image(nsImage: NSWorkspace.shared.icon(forFile: app)).resizable() } else {
            // Each one keeps its own color from the northern lights.
            let place = Double(renderer.id.unicodeScalars.reduce(0) { ($0 &* 31 &+ Int($1.value)) % 997 }) / 997
            let hue = 0.44 + place * 0.5
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .fill(LinearGradient(colors: [Color(hue: hue, saturation: 0.55, brightness: 0.95), Color(hue: hue + 0.06, saturation: 0.85, brightness: 0.68)], startPoint: .topLeading, endPoint: .bottomTrailing))
                .overlay { Text(renderer.name.prefix(1)).font(.system(size: 19, weight: .bold).width(.expanded)).foregroundStyle(.white) }
                .overlay { RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(LinearGradient(colors: [.white.opacity(0.6), .black.opacity(0.15)], startPoint: .top, endPoint: .bottom)) }
        }
    }

    /// The app that a renderer's program belongs to, or lies next to.
    static func app(_ path: String) -> String? {
        if let end = path.range(of: ".app/") { return String(path[..<end.upperBound].dropLast()) }
        let folder = (path as NSString).deletingLastPathComponent
        guard folder.hasPrefix("/Applications/") else { return nil }
        return try? FileManager.default.contentsOfDirectory(atPath: folder).filter { $0.hasSuffix(".app") }.sorted { $0.count < $1.count }.first.map { "\(folder)/\($0)" }
    }

    private func editList() {
        let file = Studio.home.appending(path: "renderers.json")
        let example = """
        [
          {
            "id": "my-renderer",
            "name": "My Renderer",
            "files": ["myscene"],
            "kind": "range",
            "chunk": 5,
            "formats": ["png", "exr"],
            "command": ["my-renderer"],
            "args": [["--scene", "{project}", "--from", "{first}", "--to", "{last}", "--out", "{stem}%04d.{ext}"]]
          }
        ]
        """
        do {
            if !FileManager.default.fileExists(atPath: file.path) {
                try FileManager.default.createDirectory(at: Studio.home, withIntermediateDirectories: true)
                try example.write(to: file, atomically: true, encoding: .utf8)
            }
            NSWorkspace.shared.open([file], withApplicationAt: URL(filePath: "/System/Applications/TextEdit.app"), configuration: NSWorkspace.OpenConfiguration())
        } catch { studio.notice = error.localizedDescription }
    }
}

// MARK: - Computers

struct ComputersPage: View {
    @Environment(Studio.self) private var studio
    @State private var name = ""
    @State private var renderer = "blender"

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Measure.group) {
                Group27(title: "Add a computer") {
                    HStack {
                        TextField("SSH name", text: $name, prompt: Text("render-pc or me@192.168.1.20")).textFieldStyle(.roundedBorder).labelsHidden().onSubmit(add)
                        Button("Add", action: add).buttonStyle(PillButton(isMain: true)).disabled(!Studio.isName(name))
                    }
                    Text("Flock reaches it through SSH, with a key and no password. It needs the same renderer and the flock-render program, which comes with Flock for Mac and Windows.")
                        .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                }
                if !studio.hosts.isEmpty {
                    Group27(title: "Your computers") {
                        HStack {
                            Text("Ask about").foregroundStyle(.secondary)
                            Picker("Renderer", selection: $renderer) { ForEach(studio.renderers.filter { !$0.savesItself }) { Text($0.name).tag($0.id) } }.labelsHidden().fixedSize()
                        }
                        ForEach(studio.hosts) { host in
                            Divider()
                            HStack(spacing: Measure.gap) {
                                Image(systemName: "desktopcomputer").font(.system(size: 20, weight: .medium)).foregroundStyle(color(host)).frame(width: 30)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(host.name).fontWeight(.semibold)
                                    Text(status(host)).font(.caption).foregroundStyle(.secondary).lineLimit(3).textSelection(.enabled)
                                }
                                Spacer()
                                if host.status == .asking { ProgressView().controlSize(.small) }
                                Button("Ask") { if let kind = studio.renderer(renderer) { studio.ask(host, for: kind) } }.buttonStyle(PillButton()).disabled(host.status == .asking)
                                Button("Remove", systemImage: "trash") { studio.remove(host) }.labelStyle(.iconOnly).buttonStyle(.borderless).foregroundStyle(.secondary)
                            }
                        }
                    }
                }
            }
            .padding(Measure.margin)
        }
        .pane(Look.paper)
        .navigationTitle("Computers")
    }

    private func add() {
        guard Studio.isName(name) else { return }
        studio.add(host: name)
        name = ""
    }

    private func color(_ host: Host) -> Color {
        if case .trouble = host.status { return Look.coral }
        if case .ready = host.status { return Look.accent }
        return .secondary
    }

    private func status(_ host: Host) -> String {
        switch host.status {
        case .unknown: "Not asked yet"
        case .asking: "Asking…"
        case .ready(let version): "Ready with \(version)"
        case .trouble(let text): text
        }
    }
}

// MARK: - Settings

struct SettingsPage: View {
    var body: some View {
        ScrollView {
            Group27(title: "Updates") { UpdateRows() }.padding(Measure.margin)
        }
        .pane(Look.paper)
        .navigationTitle("Settings")
    }
}
