import SwiftUI

@main
struct BuddyVisionApp: App {
    @UIApplicationDelegateAdaptor private var delegate: AppDelegate
    @State private var session = Session()
    @State private var lock = AppLock()
    @State private var starting = true
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            Group {
                if let api = session.api {
                    MainView(api: api)
                } else {
                    LoginView()
                }
            }
            .environment(session)
            .environment(lock)
            .onChange(of: phase, initial: true) {
                lock.follow(phase, session: session, starting: starting)
                starting = false
            }
            .onAppear { delegate.onToken = { token in Task { await session.register(token) } } }
            .tint(session.accent)
            .preferredColorScheme(session.layout.theme == "dark" ? .dark : session.layout.theme == "light" ? .light : nil)
        }
    }
}

struct MainView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(\.scenePhase) private var phase

    @State private var selection: String?

    var body: some View {
        TabView(selection: Binding(get: { selection ?? session.layout.shownTabs.first ?? "settings" }, set: { selection = $0 })) {
            ForEach(session.layout.shownTabs, id: \.self) { name in
                switch name {
                case "home": Tab("Nhà", systemImage: "house.fill", value: name) { HomeView(api: api) { selection = $0 } }
                case "cameras": Tab("Camera", systemImage: "web.camera.fill", value: name) { CamerasView(api: api) }
                default: Tab("Sự kiện", systemImage: "clock.fill", value: name) { EventsView(api: api) }
                }
            }
            Tab("Cài đặt", systemImage: "gearshape.fill", value: "settings") { SettingsView(api: api) }
        }
        .task(id: phase) {
            if phase == .active { await session.refresh() }
        }
    }
}

/// Shows an error until the person closes it.
struct ErrorAlert: ViewModifier {
    @Binding var error: Error?

    func body(content: Content) -> some View {
        content.alert("Chưa làm được", isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Button("Đóng", role: .cancel) {}
        } message: {
            Text(error?.localizedDescription ?? "")
        }
    }
}

extension View {
    func errorAlert(_ error: Binding<Error?>) -> some View { modifier(ErrorAlert(error: error)) }
}
