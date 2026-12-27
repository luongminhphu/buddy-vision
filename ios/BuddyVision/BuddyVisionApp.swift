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
            .onAppear {
                delegate.onToken = { token in Task { await session.register(token) } }
                delegate.onFailure = { session.pushFailed = true }
                delegate.onTap = { session.wanted = $0 }
            }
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
            Tab("Trợ giúp", systemImage: "questionmark.circle.fill", value: "help") { HelpView(api: api) }
            Tab("Cài đặt", systemImage: "gearshape.fill", value: "settings") { SettingsView(api: api) }
        }
        .modifier(OpensWanted(api: api))
        .task(id: phase) {
            guard phase == .active else { return }
            await session.refresh()
            while session.user == nil, !Task.isCancelled { // without a role nobody could change anything
                try? await Task.sleep(for: .seconds(5))
                await session.refresh()
            }
        }
    }
}

/// Switches between light and dark at once. Following the phone again is a choice in Giao diện.
struct ThemeButton: View {
    @Environment(Session.self) private var session
    @Environment(\.colorScheme) private var scheme
    @State private var error: Error?

    var body: some View {
        let dark = scheme == .dark
        Button(dark ? "Nền sáng" : "Nền tối", systemImage: dark ? "sun.max" : "moon") {
            Task { do { try await session.arrange { $0.theme = dark ? "light" : "dark" } } catch { self.error = error } }
        }
        .errorAlert($error)
    }
}

/// Shows an error until the person closes it.
struct ErrorAlert: ViewModifier {
    @Binding var error: Error?

    func body(content: Content) -> some View {
        content.alert(Text(error is Restored ? "Đã khôi phục" : "Chưa làm được"), isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Button("Đóng", role: .cancel) {}
        } message: {
            Text(error?.localizedDescription ?? "")
        }
    }
}

/// The Huỷ of a form. It asks first when something was typed, and a swipe can't throw that away.
private struct Cancels: ViewModifier {
    var changed: Bool
    var busy: Bool // what was asked for is on its way and can't be called back
    @Environment(\.dismiss) private var dismiss
    @State private var asking = false

    func body(content: Content) -> some View {
        content
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { if changed { asking = true } else { dismiss() } }.disabled(busy) } }
            .interactiveDismissDisabled(changed || busy)
            .confirmationDialog("Bỏ các thay đổi chưa lưu?", isPresented: $asking, titleVisibility: .visible) {
                Button("Bỏ thay đổi", role: .destructive) { dismiss() }
            }
    }
}

/// The back button of a pushed page asks first while something typed there is not saved.
private struct KeepsTyped: ViewModifier {
    var changed: Bool
    @Environment(\.unsaved) private var unsaved
    @Environment(\.dismiss) private var dismiss
    @State private var asking = false

    func body(content: Content) -> some View {
        content
            .navigationBarBackButtonHidden(changed)
            .onChange(of: changed) { unsaved?.wrappedValue = changed }
            .onDisappear { unsaved?.wrappedValue = false }
            .toolbar { if changed { ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { asking = true } } } }
            .confirmationDialog("Bỏ các thay đổi chưa lưu?", isPresented: $asking, titleVisibility: .visible) {
                Button("Bỏ thay đổi", role: .destructive) { dismiss() }
            }
    }
}

/// The Lưu of a form, which shows that it is at work.
struct SaveButton: View {
    var busy: Bool
    var action: () -> Void

    var body: some View { if busy { ProgressView() } else { Button("Lưu", action: action) } }
}

/// One part of a page that did not load, while the rest did.
struct RetryRow: View {
    var text: LocalizedStringKey
    var retry: () async -> Void

    var body: some View {
        HStack {
            Label(text, systemImage: "wifi.slash")
            Spacer()
            Button("Thử lại") { Task { await retry() } }.buttonStyle(.borderless).frame(minHeight: 44)
        }
    }
}

/// Waits for a list, and offers another try when that takes long or has failed.
struct LoadingOrRetry: View {
    var load: () async -> Void
    @State private var tries = 0
    @State private var slow = false

    var body: some View {
        VStack(spacing: 12) {
            ProgressView()
            if slow { Button("Thử lại") { slow = false; tries += 1; Task { await load() } } }
        }
        .frame(maxWidth: .infinity)
        .task(id: tries) {
            guard (try? await Task.sleep(for: .seconds(6))) != nil else { return }
            slow = true
        }
    }
}

/// So that the answer to what was typed can be seen.
func hideKeyboard() { UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil) }

extension View {
    func errorAlert(_ error: Binding<Error?>) -> some View { modifier(ErrorAlert(error: error)) }
    func cancels(_ changed: Bool, busy: Bool = false) -> some View { modifier(Cancels(changed: changed, busy: busy)) }
    func keepsTyped(_ changed: Bool) -> some View { modifier(KeepsTyped(changed: changed)) }
}
