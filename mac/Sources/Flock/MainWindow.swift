import FlockCore
import SwiftUI

struct MainWindow: View {
    @Environment(Studio.self) private var studio
    @State private var isTarget = false

    var body: some View {
        @Bindable var studio = studio
        NavigationSplitView {
            Sidebar().navigationSplitViewColumnWidth(min: 210, ideal: 240, max: 320)
        } detail: {
            Group {
                switch studio.page ?? .new {
                case .new: if studio.draft == nil { Welcome(isTarget: isTarget) } else { NewRender() }
                case .job(let id): if let job = studio.job(id) { JobPage(job: job).id(id) }
                case .renderers: RenderersPage()
                case .computers: ComputersPage()
                case .settings: SettingsPage()
                }
            }
            .frame(minWidth: 620)
        }
        .toolbarBackgroundVisibility(.hidden, for: .windowToolbar)
        .tint(Look.accent)
        .dropDestination(for: URL.self) { urls, _ in
            guard let url = urls.first(where: \.isFileURL) else { return false }
            studio.open(url)
            return true
        } isTargeted: { isTarget = $0 }
        .alert("Flock", isPresented: Binding(get: { studio.notice != nil }, set: { if !$0 { studio.notice = nil } })) {
            Button("OK") {}
        } message: { Text(studio.notice ?? "") }
    }
}

// MARK: - Sidebar

struct Sidebar: View {
    @Environment(Studio.self) private var studio

    var body: some View {
        @Bindable var studio = studio
        List(selection: $studio.page) {
            row(.new, "New Render", "plus.circle.fill", Look.mint)
            row(.renderers, "Renderers", "cube.transparent.fill", Color(red: 0.55, green: 0.74, blue: 1))
            row(.computers, "Computers", "desktopcomputer", Color(red: 1, green: 0.62, blue: 0.70))
            row(.settings, "Settings", "gearshape.fill", Color(red: 0.85, green: 0.86, blue: 0.92))
            if !studio.jobs.isEmpty {
                Section {
                    ForEach(studio.jobs) { job in
                        JobRow(job: job, isSelected: studio.page == .job(job.id)).tag(Page.job(job.id))
                            .listRowInsets(EdgeInsets(top: 0, leading: -6, bottom: 0, trailing: -6))
                            .contextMenu {
                                Button("Show in Finder") { reveal(job) }
                                if job.state == .rendering || job.state == .waiting { Button("Stop") { studio.stop(job.id) } }
                                Divider()
                                Button("Remove from List") { studio.forget(job.id) }.disabled(job.state == .rendering)
                            }
                    }
                } header: { Text("Renders").foregroundStyle(.white.opacity(0.75)) }
            }
        }
        .scrollContentBackground(.hidden)
        .background(Look.wall.ignoresSafeArea())
        .environment(\.colorScheme, .dark)
    }

    private func row(_ page: Page, _ title: String, _ symbol: String, _ color: Color) -> some View {
        HStack(spacing: 10) {
            Image(systemName: symbol).font(.system(size: 16, weight: .medium)).foregroundStyle(color).frame(width: 30)
            Text(title).fontWeight(studio.page == page ? .semibold : .regular)
            Spacer(minLength: 0)
        }
        .foregroundStyle(.white).padding(.horizontal, Measure.tight).frame(height: 34)
        .background { if studio.page == page { RoundedRectangle(cornerRadius: Measure.row, style: .continuous).fill(.white.opacity(0.22)) } }
        .background(OwnSelection()).tag(page)
        .listRowInsets(EdgeInsets(top: 0, leading: -6, bottom: 0, trailing: -6))
    }
}

@MainActor func reveal(_ job: Job) {
    let manager = FileManager.default
    if let first = job.pictures.keys.min(), let url = job.picture(first), manager.fileExists(atPath: url.path) { NSWorkspace.shared.activateFileViewerSelecting([url]) }
    else if manager.fileExists(atPath: job.output.path) { NSWorkspace.shared.open(job.output) }
    else { NSWorkspace.shared.activateFileViewerSelecting([job.project]) }
}

struct JobRow: View {
    @Environment(Studio.self) private var studio
    let job: Job, isSelected: Bool

    var body: some View {
        HStack(spacing: 10) {
            ZStack {
                Circle().stroke(.white.opacity(0.18), lineWidth: 3)
                Circle().trim(from: 0, to: job.progress).stroke(job.state == .failed ? AnyShapeStyle(Color(red: 1, green: 0.5, blue: 0.56)) : AnyShapeStyle(Look.mint), style: StrokeStyle(lineWidth: 3, lineCap: .round)).rotationEffect(.degrees(-90))
                Image(systemName: job.state.symbol).font(.system(size: 9, weight: .bold))
            }
            .frame(width: 24, height: 24).padding(3)
            VStack(alignment: .leading, spacing: 1) {
                Text(job.name).fontWeight(isSelected ? .semibold : .regular).lineLimit(1).truncationMode(.middle)
                Text(detail).font(.caption).foregroundStyle(.white.opacity(0.72)).lineLimit(1)
            }
            Spacer(minLength: 0)
        }
        .foregroundStyle(.white).padding(.horizontal, Measure.tight).padding(.vertical, 6)
        .background { if isSelected { RoundedRectangle(cornerRadius: Measure.row, style: .continuous).fill(.white.opacity(0.22)) } }
        .background(OwnSelection())
        .help(job.project.path)
        .accessibilityElement(children: .combine)
    }

    private var detail: String {
        switch job.state {
        case .waiting: "Waiting"
        case .rendering: "\(job.pictures.count) of \(job.total.frames)"
        case .stopped: "Stopped at \(job.pictures.count) of \(job.total)"
        case .failed: "Needs a look"
        case .finished: "\(job.total.frames), done"
        }
    }
}

extension Job.State {
    var symbol: String {
        switch self {
        case .waiting: "clock"
        case .rendering: "play.fill"
        case .stopped: "pause.fill"
        case .failed: "exclamationmark"
        case .finished: "checkmark"
        }
    }
}

// MARK: - First page

struct Welcome: View {
    @Environment(Studio.self) private var studio
    let isTarget: Bool

    var body: some View {
        VStack(spacing: 24) {
            Image(nsImage: Look.birds).resizable().scaledToFit().frame(maxWidth: 520, maxHeight: 340)
                .shadow(color: .black.opacity(0.45), radius: 30, y: 26).accessibilityHidden(true)
                .scaleEffect(isTarget ? 1.05 : 1).animation(.smooth, value: isTarget)
            VStack(spacing: 12) {
                Text("Many wings, one render").font(.system(size: 38, weight: .bold).width(.expanded)).minimumScaleFactor(0.7).lineLimit(1)
                Text("Drop a project here. Flock hands its frames to this Mac and your other computers, and goes on where it stopped.")
                    .font(.title3).foregroundStyle(.white.opacity(0.88)).multilineTextAlignment(.center).frame(maxWidth: 470)
            }
            Button("Choose Project…") { studio.chooseProject() }.buttonStyle(PillButton(isMain: true, onWall: true))
            if !installed.isEmpty {
                Text("Found on this Mac: \(installed.formatted(.list(type: .and)))").font(.callout).foregroundStyle(.white.opacity(0.78))
            }
        }
        .foregroundStyle(.white).padding(40).frame(maxWidth: .infinity, maxHeight: .infinity)
        .background {
            ZStack {
                Look.aurora
                RadialGradient(colors: [Look.mint.opacity(0.38), .clear], center: UnitPoint(x: 0.52, y: 0.32), startRadius: 10, endRadius: 430)
                if isTarget {
                    RoundedRectangle(cornerRadius: Measure.card, style: .continuous).strokeBorder(.white.opacity(0.8), style: StrokeStyle(lineWidth: 2, dash: [8, 6])).padding(Measure.tight)
                }
            }
            .ignoresSafeArea()
        }
        .toolbar(removing: .title)
    }

    private var installed: [String] { studio.renderers.filter { $0.path != nil }.map(\.name) }
}
