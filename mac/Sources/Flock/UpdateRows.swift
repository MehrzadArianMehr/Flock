import FlockCore
import SwiftUI

extension Updater {
    static let app = Updater(UpdateSource(repository: "MehrzadArianMehr/Flock", file: ("Flock-", "-macos-\(Bundle.main.isUniversal ? "universal" : UpdateSource.thisMac).zip")))
}

/// The part of Settings that keeps the app up to date.
struct UpdateRows: View {
    @Bindable var updater = Updater.app

    var body: some View {
        line { Text("Version") } right: { Text(updater.current.description).foregroundStyle(.secondary) }
        Divider()
        line {
            VStack(alignment: .leading, spacing: 2) {
                Text("Update automatically")
                Text("Looks on GitHub a few times a day. A new version is checked, then installed when nothing renders and you're not using Flock.")
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
        } right: { Toggle("Update automatically", isOn: $updater.isAutomatic).labelsHidden().toggleStyle(.switch).tint(Look.accent) }
        Divider()
        line {
            if updater.isReady { Button("Install and Restart") { updater.installNow() }.buttonStyle(PillButton(isMain: true)) }
            else { Button("Check Now") { updater.check() }.buttonStyle(PillButton()).disabled(updater.isWorking) }
            if updater.isWorking { ProgressView().controlSize(.small) }
            Text(updater.status).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        } right: { Link("All versions", destination: updater.page) }
    }

    private func line(@ViewBuilder _ left: () -> some View, @ViewBuilder right: () -> some View) -> some View {
        HStack(spacing: Measure.gap) { left(); Spacer(minLength: Measure.gap); right() }
    }
}
