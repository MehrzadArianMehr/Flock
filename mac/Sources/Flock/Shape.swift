import SwiftUI

/// The measures of macOS 27, in one place: every window corner is 20 points,
/// and whatever sits inside a rounded shape shares its center, so its radius
/// is the outer one less the gap between them.
enum Measure {
    static let window: CGFloat = 20
    /// From the edge of a pane to its content.
    static let margin: CGFloat = 20
    /// Between groups, between things in a group, and inside small parts.
    static let group: CGFloat = 20, gap: CGFloat = 12, tight: CGFloat = 8
    /// A card sits 8 points from the window's edge, and a row 10.
    static let card = inside(window, by: tight), row = inside(window, by: 10)

    static func inside(_ radius: CGFloat, by gap: CGFloat) -> CGFloat { max(radius - gap, 6) }
}

/// Light falls from straight above: a bright line on the upper edge and a
/// darker one below. Content lies flat, and only controls float.
struct Lit<S: InsettableShape>: ViewModifier {
    let shape: S, fill: AnyShapeStyle, floats: Bool
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let isDark = scheme == .dark
        content.background {
            shape.fill(fill)
                .overlay {
                    shape.strokeBorder(LinearGradient(stops: [
                        .init(color: .white.opacity(isDark ? (floats ? 0.42 : 0.16) : (floats ? 0.75 : 0.95)), location: 0),
                        .init(color: .white.opacity(isDark ? 0.08 : 0.35), location: 0.35),
                        .init(color: .black.opacity(isDark ? 0.35 : (floats ? 0.16 : 0.09)), location: 1),
                    ], startPoint: .top, endPoint: .bottom), lineWidth: 1)
                }
                .shadow(color: .black.opacity(floats ? (isDark ? 0.45 : 0.16) : (isDark ? 0.25 : 0.05)), radius: floats ? 10 : 1.5, y: floats ? 4 : 1)
        }
    }
}

extension View {
    /// Content: a flat card.
    func card(_ radius: CGFloat = Measure.card) -> some View {
        modifier(Lit(shape: RoundedRectangle(cornerRadius: radius, style: .continuous), fill: AnyShapeStyle(Look.card), floats: false))
    }

    /// A control, floating above the content.
    func floating(_ shape: some InsettableShape, _ fill: some ShapeStyle) -> some View {
        modifier(Lit(shape: shape, fill: AnyShapeStyle(fill), floats: true))
    }
}

extension View {
    /// A pane with its color, and one even bar behind the toolbar that ends in
    /// a hard edge. The sidebar has no bar: it runs to the window's edges.
    func pane(_ fill: some ShapeStyle) -> some View {
        frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Rectangle().fill(fill).ignoresSafeArea())
            .overlay(alignment: .top) {
                Look.bar.frame(height: 0).background(Look.bar.ignoresSafeArea(edges: .top))
                    .overlay(alignment: .bottom) { Rectangle().fill(.black.opacity(0.10)).frame(height: 1) }
                    .allowsHitTesting(false).accessibilityHidden(true)
            }
    }
}
