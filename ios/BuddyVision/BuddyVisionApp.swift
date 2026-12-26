import SwiftUI

@main
struct BuddyVisionApp: App {
    @State private var session = Session()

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
            .tint(.accentColor)
        }
    }
}

struct MainView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(\.scenePhase) private var phase

    var body: some View {
        TabView {
            Tab("Nhà", systemImage: "house.fill") { HomeView(api: api) }
            Tab("Camera", systemImage: "web.camera.fill") { CamerasView(api: api) }
            Tab("Sự kiện", systemImage: "clock.fill") { EventsView(api: api) }
            Tab("Cài đặt", systemImage: "gearshape.fill") { SettingsView(api: api) }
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
