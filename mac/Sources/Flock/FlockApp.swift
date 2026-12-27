import FlockCore
import SwiftUI

@main
struct FlockApp: App {
    @NSApplicationDelegateAdaptor private var delegate: Delegate
    @State private var studio = Studio()

    var body: some Scene {
        Window("Flock", id: "main") {
            MainWindow()
                .environment(studio)
                .frame(minWidth: 900, minHeight: 600)
                .onAppear { delegate.studio = studio; studio.start(); Updater.app.start { [studio] in studio.running != nil } }
                .onOpenURL { studio.open($0) }
        }
        .defaultSize(width: 1160, height: 780)
        .commands {
            CommandGroup(after: .appInfo) { Button("Check for Updates…") { Updater.app.check(); studio.page = .settings } }
            CommandGroup(replacing: .newItem) {
                Button("New Render…") { studio.chooseProject() }.keyboardShortcut("o")
            }
        }
    }
}

final class Delegate: NSObject, NSApplicationDelegate {
    @MainActor var studio: Studio?

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { studio?.running == nil }

    func applicationWillTerminate(_ notification: Notification) { MainActor.assumeIsolated { Updater.app.quit() } }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let studio, let job = studio.running else { return .terminateNow }
        let alert = NSAlert()
        alert.messageText = "Stop rendering “\(job.name)” and quit?"
        alert.informativeText = "The \(job.pictures.count.frames) finished so far are kept. You can go on from there later."
        alert.addButton(withTitle: "Stop and Quit")
        alert.addButton(withTitle: "Keep Rendering")
        guard alert.runModal() == .alertFirstButtonReturn else { return .terminateCancel }
        Task { @MainActor in
            await studio.quit()
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    #if DEBUG
    /// `FLOCK_SNAPSHOT=folder` saves pictures of every page and quits.
    func applicationDidFinishLaunching(_ notification: Notification) {
        guard let target = ProcessInfo.processInfo.environment["FLOCK_SNAPSHOT"] else { return }
        Task { @MainActor in
            for _ in 0..<50 where studio?.renderers.isEmpty != false { try? await Task.sleep(for: .milliseconds(200)) }
            guard let studio else { return NSApp.terminate(nil) }
            let project = ProcessInfo.processInfo.environment["FLOCK_PROJECT"].map { URL(filePath: $0) }
            for appearance in [NSAppearance.Name.aqua, .darkAqua] {
                NSApp.appearance = NSAppearance(named: appearance)
                studio.draft = nil
                studio.page = .new
                await picture("0-welcome", appearance, target)
                if let project {
                    studio.open(project)
                    for _ in 0..<60 where studio.draft?.isReading == true { try? await Task.sleep(for: .milliseconds(200)) }
                    await picture("1-new", appearance, target)
                }
                for (index, job) in studio.jobs.enumerated() { studio.page = .job(job.id); await picture("2-job\(index)", appearance, target) }
                studio.page = .renderers; await picture("3-renderers", appearance, target)
                studio.page = .computers; await picture("4-computers", appearance, target)
                studio.page = .settings; await picture("7-settings", appearance, target)
            }
            if ProcessInfo.processInfo.environment["FLOCK_RUN"] != nil, let job = studio.jobs.first {
                studio.page = .job(job.id)
                studio.resume(job.id)
                for _ in 0..<300 where studio.job(job.id)?.pictures.count == job.pictures.count { try? await Task.sleep(for: .milliseconds(200)) }
                await picture("5-rendering", .darkAqua, target)
                NSApp.appearance = NSAppearance(named: .aqua)
                await picture("5-rendering", .aqua, target)
                studio.stop(job.id)
                for _ in 0..<100 where studio.running != nil { try? await Task.sleep(for: .milliseconds(200)) }
                print("stopped:", studio.job(job.id)?.state.rawValue ?? "", studio.job(job.id)?.pictures.count ?? 0, studio.job(job.id)?.note ?? "")
                studio.resume(job.id)
                for _ in 0..<600 where studio.running != nil { try? await Task.sleep(for: .milliseconds(200)) }
                await picture("6-finished", .aqua, target)
                print("finished:", studio.job(job.id)?.state.rawValue ?? "", studio.job(job.id)?.pictures.count ?? 0)
            }
            NSApp.terminate(nil)
        }
    }

    @MainActor private func picture(_ name: String, _ appearance: NSAppearance.Name, _ folder: String) async {
        try? await Task.sleep(for: .milliseconds(1500))
        guard let window = NSApp.windows.first(where: { $0.styleMask.contains(.resizable) && $0.frame.width > 600 }), let view = window.contentView?.superview,
              let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { return }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        try? bitmap.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: folder).appending(path: "\(name)-\(appearance == .aqua ? "light" : "dark").png"))
    }
    #endif
}
