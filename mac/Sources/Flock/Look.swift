import SwiftUI

/// Flock's colors: the northern lights behind glass birds.
enum Look {
    static func color(_ light: UInt32, _ dark: UInt32) -> Color {
        Color(nsColor: NSColor(name: nil) { appearance in
            let hex = appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? dark : light
            return NSColor(srgbRed: Double(hex >> 16 & 255) / 255, green: Double(hex >> 8 & 255) / 255, blue: Double(hex & 255) / 255, alpha: 1)
        })
    }

    static let accent = color(0x00806F, 0x4FE3C8)
    static let coral = color(0xE0365A, 0xFF7C8E)
    static let mint = Color(red: 0.36, green: 0.96, blue: 0.80)
    static let paper = LinearGradient(colors: [color(0xF1F8F7, 0x07131A), color(0xDDE9F3, 0x101436)], startPoint: .top, endPoint: .bottom)
    static let bar = color(0xEBF4F4, 0x0A1922)
    static let card = color(0xFFFFFF, 0x14253A)
    static let well = color(0xE6EFF2, 0x0B1826)
    /// The sidebar, top to bottom.
    static let wall = LinearGradient(colors: [color(0x04756F, 0x035A58), color(0x0B3F78, 0x092E5A), color(0x2A1466, 0x1C0D49)], startPoint: .top, endPoint: .bottom)
    /// Large surfaces, corner to corner.
    static let aurora = LinearGradient(colors: [color(0x06302F, 0x052625), color(0x007F78, 0x006A66), color(0x1D4FC4, 0x1A44A8), color(0x6A2FD0, 0x5526B0)], startPoint: .topLeading, endPoint: .bottomTrailing)
    static let glow = LinearGradient(colors: [color(0x00A08C, 0x00A892), color(0x0071A6, 0x006DA8)], startPoint: .topLeading, endPoint: .bottomTrailing)
    static let track = LinearGradient(colors: [mint, Color(red: 0.42, green: 0.62, blue: 1), Color(red: 0.76, green: 0.52, blue: 1), Color(red: 1, green: 0.55, blue: 0.66)], startPoint: .leading, endPoint: .trailing)

    /// A picture from the app's Art folder.
    static func art(_ name: String) -> NSImage {
        if let image = Bundle.main.url(forResource: name, withExtension: "png", subdirectory: "Art").flatMap(NSImage.init(contentsOf:)) { return image }
        #if DEBUG
        return NSImage(contentsOf: URL(fileURLWithPath: #filePath).appending(path: "../../../Resources/Art/\(name).png").standardizedFileURL) ?? NSImage()
        #else
        return NSImage()
        #endif
    }

    @MainActor static let birds = art("birds")
    @MainActor static let bird = art("bird")
}

extension Font {
    static let display = Font.system(size: 26, weight: .bold).width(.expanded)
    static let heading = Font.system(size: 15, weight: .semibold).width(.expanded)
}

struct PillButton: ButtonStyle {
    var isMain = false
    var onWall = false
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label.font(.body.weight(.semibold)).lineLimit(1)
            .padding(.horizontal, 16).padding(.vertical, 8)
            .foregroundStyle(isMain ? (onWall ? Color(red: 0.02, green: 0.30, blue: 0.32) : .white) : (onWall ? .white : Look.accent))
            .floating(Capsule(), isMain ? (onWall ? AnyShapeStyle(.white) : AnyShapeStyle(Look.glow)) : (onWall ? AnyShapeStyle(.white.opacity(0.16)) : AnyShapeStyle(Look.card)))
            .opacity(isEnabled ? (configuration.isPressed ? 0.75 : 1) : 0.45)
            .scaleEffect(configuration.isPressed ? 0.97 : 1)
            .contentShape(.capsule)
    }
}

/// The way a render has come, with a bird at its head.
struct Flight: View {
    let progress: Double, isMoving: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        GeometryReader { space in
            let head = 12 + (space.size.width - 24) * min(1, max(0, progress))
            ZStack(alignment: .leading) {
                Capsule().fill(.black.opacity(0.35)).overlay { Capsule().strokeBorder(.white.opacity(0.14)) }
                Look.track.mask(alignment: .leading) { Capsule().frame(width: head) }
                    .shadow(color: Look.mint.opacity(0.5), radius: 6)
                Image(nsImage: Look.bird).resizable().scaledToFit().frame(width: 58, height: 58)
                    .shadow(color: .black.opacity(0.4), radius: 6, y: 5).position(x: min(head, space.size.width - 14), y: 0)
            }
            .animation(reduceMotion ? nil : .smooth(duration: 0.6), value: progress)
        }
        .frame(height: 12).padding(.top, 26)
        .accessibilityElement().accessibilityLabel("Progress").accessibilityValue(progress.formatted(.percent.precision(.fractionLength(0))))
    }
}

/// Turns off the list's own selection box, for rows that draw theirs.
struct OwnSelection: NSViewRepresentable {
    final class Finder: NSView {
        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            var view = superview
            while let next = view, !(next is NSTableView) { view = next.superview }
            (view as? NSTableView)?.selectionHighlightStyle = .none
        }
    }
    func makeNSView(context: Context) -> Finder { Finder() }
    func updateNSView(_ view: Finder, context: Context) {}
}

extension Int { var frames: String { self == 1 ? "1 frame" : "\(formatted()) frames" } }

extension Double {
    /// Seconds as a person would say them: "2 min, 10 sec".
    var spoken: String {
        let units: Set<Duration.UnitsFormatStyle.Unit> = self < 60 ? [.seconds] : [.days, .hours, .minutes]
        return Duration.seconds(self < 60 ? rounded(.up) : self).formatted(.units(allowed: units, width: .abbreviated, maximumUnitCount: 2))
    }
}
