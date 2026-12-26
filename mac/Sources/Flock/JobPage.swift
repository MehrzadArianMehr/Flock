import FlockCore
import ImageIO
import SwiftUI

struct JobPage: View {
    @Environment(Studio.self) private var studio
    let job: Job

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Measure.group) {
                Hero(job: job)
                if job.state == .rendering, !studio.members.isEmpty { Team(members: studio.members) }
                if !job.problems.isEmpty || job.note != nil && job.state != .rendering { Problems(job: job) }
                if studio.renderer(job.renderer)?.savesItself != true { Mosaic(job: job) }
            }
            .padding(Measure.margin)
        }
        .pane(Look.paper)
        .navigationTitle(job.name)
        .navigationSubtitle("\(studio.renderer(job.renderer)?.name ?? job.renderer), frames \(job.first) to \(job.last)")
        .toolbar {
            ToolbarItem { Button("Show in Finder", systemImage: "folder") { reveal(job) }.help("Show the frames in the Finder") }
        }
    }
}

private struct Hero: View {
    @Environment(Studio.self) private var studio
    let job: Job

    var body: some View {
        VStack(alignment: .leading, spacing: Measure.gap) {
            HStack(alignment: .top) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).font(.heading).foregroundStyle(.white.opacity(0.85))
                    Text(job.progress.formatted(.percent.precision(.fractionLength(0))))
                        .font(.system(size: 76, weight: .bold).width(.expanded)).monospacedDigit().contentTransition(.numericText())
                        .animation(.smooth, value: job.pictures.count)
                    TimelineView(.periodic(from: .now, by: 1)) { _ in Text(detail).font(.callout).foregroundStyle(.white.opacity(0.85)).monospacedDigit() }
                }
                Spacer(minLength: 0)
            }
            Flight(progress: job.progress, isMoving: job.state == .rendering)
            HStack {
                switch job.state {
                case .rendering: Button(job.note == "Stopping…" ? "Stopping…" : "Stop") { studio.stop(job.id) }.buttonStyle(PillButton(onWall: true)).disabled(job.note == "Stopping…")
                case .waiting: Button("Don't Render") { studio.stop(job.id) }.buttonStyle(PillButton(onWall: true))
                case .stopped, .failed: Button(job.pictures.isEmpty ? "Render" : "Go On") { studio.resume(job.id) }.buttonStyle(PillButton(isMain: true, onWall: true))
                case .finished: EmptyView()
                }
                Button("Show Frames") { reveal(job) }.buttonStyle(PillButton(isMain: job.state == .finished, onWall: true))
            }
            .padding(.top, 4)
        }
        .foregroundStyle(.white).padding(Measure.margin)
        .background(alignment: .topTrailing) {
            Image(nsImage: Look.birds).resizable().scaledToFit().frame(height: 186).offset(x: -16, y: 6)
                .shadow(color: .black.opacity(0.35), radius: 18, y: 16).accessibilityHidden(true)
        }
        .background { ZStack { Look.aurora; RadialGradient(colors: [Look.mint.opacity(0.35), .clear], center: UnitPoint(x: 0.84, y: 0.35), startRadius: 5, endRadius: 280) } }
        .clipShape(.rect(cornerRadius: Measure.window, style: .continuous))
        .floating(RoundedRectangle(cornerRadius: Measure.window, style: .continuous), .clear)
    }

    private var title: String {
        switch job.state {
        case .waiting: "Waiting for its turn"
        case .rendering: studio.members.contains { $0.first != nil } ? "Rendering" : "Getting ready"
        case .stopped: "Stopped"
        case .failed: job.pictures.isEmpty ? "It didn't work" : "Some frames are missing"
        case .finished: "All done"
        }
    }

    private var detail: String {
        var text = "\(job.pictures.count) of \(job.total.frames)"
        if job.state == .rendering, let left = studio.timeLeft, left > 0 { text += ", about \(left.spoken) left" }
        if job.state == .finished {
            text = studio.renderer(job.renderer)?.savesItself == true ? "Saved where the project says" : job.total.frames
            text += " in \(job.seconds.spoken)"
        }
        return text
    }
}

private struct Team: View {
    let members: [Member]

    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 220), spacing: Measure.gap)], spacing: Measure.gap) {
            ForEach(members) { member in
                HStack(spacing: 10) {
                    Image(systemName: member.name.hasPrefix("This computer") ? "macbook" : "desktopcomputer").font(.system(size: 18, weight: .medium))
                        .foregroundStyle(member.trouble == nil ? Look.accent : Look.coral).frame(width: 28)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(member.name.replacingOccurrences(of: "This computer", with: "This Mac")).fontWeight(.semibold).lineLimit(1)
                        Text(status(member)).font(.caption).foregroundStyle(.secondary).lineLimit(1).help(member.trouble ?? member.version)
                    }
                    Spacer(minLength: 0)
                    if member.saved > 0 { Text(member.saved.formatted()).font(.heading).monospacedDigit().help("Frames from here") }
                }
                .padding(Measure.gap).card()
            }
        }
    }

    private func status(_ member: Member) -> String {
        if let trouble = member.trouble { return "Can't help: \(trouble)" }
        guard let first = member.first, let last = member.last else { return member.version.isEmpty ? "Getting ready" : "Free" }
        return first == last ? "Frame \(first)" : "Frames \(first) to \(last)"
    }
}

private struct Problems: View {
    let job: Job

    var body: some View {
        VStack(alignment: .leading, spacing: Measure.gap) {
            if let note = job.note { Label(note, systemImage: "exclamationmark.triangle.fill").foregroundStyle(Look.coral).font(.body.weight(.semibold)).textSelection(.enabled) }
            ForEach(job.problems.prefix(8), id: \.self) { problem in
                DisclosureGroup {
                    Text(problem.message).font(.caption.monospaced()).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
                        .padding(10).background(Look.well, in: .rect(cornerRadius: Measure.inside(Measure.card, by: 6), style: .continuous))
                } label: {
                    Text("\(problem.first == problem.last ? "Frame \(problem.first)" : "Frames \(problem.first) to \(problem.last)"): \(problem.message.split(separator: "\n").first.map(String.init) ?? "")").lineLimit(2)
                }
            }
            if job.problems.count > 8 { Text("and \((job.problems.count - 8).formatted()) more").foregroundStyle(.secondary) }
        }
        .padding(Measure.gap).frame(maxWidth: .infinity, alignment: .leading).card()
    }
}

/// Every frame as a small glass tile. Its picture lands there when it is done.
private struct Mosaic: View {
    @Environment(Studio.self) private var studio
    let job: Job

    var body: some View {
        VStack(alignment: .leading, spacing: Measure.gap) {
            Text("Frames").font(.heading)
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 104, maximum: 160), spacing: Measure.tight)], spacing: Measure.tight) {
                ForEach(job.first...job.last, id: \.self) { frame in
                    Tile(frame: frame, url: job.picture(frame), state: state(frame))
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func state(_ frame: Int) -> Tile.State {
        if job.pictures[frame] != nil { return .done }
        if job.state == .rendering, studio.members.contains(where: { ($0.first ?? .max) <= frame && frame <= ($0.last ?? .min) }) { return .rendering }
        return job.problems.contains { $0.first <= frame && frame <= $0.last } ? .failed : .waiting
    }
}

private struct Tile: View {
    enum State { case waiting, rendering, failed, done }
    let frame: Int, url: URL?, state: State
    @SwiftUI.State private var image: CGImage?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 9, style: .continuous)
        ZStack {
            switch state {
            case .waiting: shape.fill(Look.well)
            case .failed: shape.fill(Look.coral.opacity(0.18)); Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(Look.coral)
            case .rendering:
                shape.fill(Look.glow)
                Image(nsImage: Look.bird).resizable().scaledToFit().padding(10)
                    .phaseAnimator([false, true]) { view, up in view.offset(y: reduceMotion ? 0 : up ? -3 : 3) } animation: { _ in .easeInOut(duration: 0.9) }
            case .done:
                shape.fill(Look.track.opacity(0.55))
                if let image { Image(decorative: image, scale: 2).resizable().scaledToFill().transition(.opacity) }
            }
        }
        .aspectRatio(16 / 9, contentMode: .fit)
        .overlay(alignment: .bottomLeading) {
            Text(frame.formatted(.number.grouping(.never))).font(.system(size: 10, weight: .semibold).width(.expanded)).monospacedDigit()
                .foregroundStyle(state == .done || state == .rendering ? AnyShapeStyle(.white) : AnyShapeStyle(.secondary))
                .padding(.horizontal, 5).padding(.vertical, 1.5)
                .background { if state == .done || state == .rendering { Capsule().fill(.black.opacity(0.45)) } }.padding(4)
        }
        .clipShape(shape)
        .overlay { shape.strokeBorder(LinearGradient(colors: [.white.opacity(0.45), .black.opacity(0.12)], startPoint: .top, endPoint: .bottom), lineWidth: 1) }
        .task(id: url) {
            guard let url else { return image = nil }
            let small = await Thumbnail.make(url)
            withAnimation(reduceMotion ? nil : .easeOut(duration: 0.35)) { image = small }
        }
        .onTapGesture(count: 2) { if let url { NSWorkspace.shared.open(url) } }
        .contextMenu { if let url { Button("Open") { NSWorkspace.shared.open(url) }; Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([url]) } } }
        .help(state == .done ? "Double-click to open frame \(frame)" : "Frame \(frame)")
        .accessibilityElement().accessibilityLabel("Frame \(frame)").accessibilityValue(["waiting", "rendering", "failed", "done"][[State.waiting, .rendering, .failed, .done].firstIndex(of: state)!])
    }
}

private enum Thumbnail {
    static func make(_ url: URL) async -> CGImage? {
        await Task.detached(priority: .utility) {
            guard let source = CGImageSourceCreateWithURL(url as CFURL, nil) else { return nil }
            return CGImageSourceCreateThumbnailAtIndex(source, 0, [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceThumbnailMaxPixelSize: 320,
                                                                    kCGImageSourceCreateThumbnailWithTransform: true] as CFDictionary)
        }.value
    }
}
