import AVFoundation
import SwiftUI
import UserNotifications

/// Alerts on this iPhone: on or off, what they are about, and one to try.
struct NotificationsView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(\.openURL) private var openURL
    @Environment(\.scenePhase) private var phase
    @State private var permission = UNAuthorizationStatus.notDetermined
    @State private var busy = false
    @State private var trying = false
    @State private var error: Error?

    private var allowed: Bool { ![.denied, .notDetermined].contains(permission) }

    var body: some View {
        SoftForm {
            Section {
                if permission == .denied {
                    Button("Mở Cài đặt để bật thông báo", systemImage: "gear") { openURL(URL(string: UIApplication.openNotificationSettingsURLString)!) }
                } else {
                    Toggle(isOn: Binding(get: { allowed && !session.alertsOff }, set: turn)) { Label("Báo khi trong nhà có việc", systemImage: "bell.badge") }.disabled(busy)
                }
            } header: {
                Text("Trên iPhone này")
            } footer: {
                if permission == .denied {
                    Text("iPhone đang chặn thông báo của Buddy Vision.")
                } else if allowed, !session.alertsOff, session.pushFailed {
                    Text("iPhone chưa đăng ký nhận thông báo với Apple được. Hãy kiểm tra mạng rồi mở lại ứng dụng.")
                } else if allowed, !session.alertsOff, session.pushReady == false {
                    Text("Máy chủ chưa cài đặt thông báo đẩy, nên cảnh báo chỉ hiện khi bạn mở ứng dụng.")
                } else {
                    Text("iPhone báo khi có việc cần xem, khi camera mất kết nối quá 2 phút và khi camera hoạt động lại. Chạm vào thông báo để mở camera đó.")
                }
            }
            if allowed, !session.alertsOff {
                Section {
                    Button("Xem thử thông báo", systemImage: "bell") { run { try await tryOne() } }.disabled(trying)
                } footer: {
                    Text("Thông báo thử hiện sau 5 giây. Nó chỉ nằm trong iPhone, không đi qua máy chủ.")
                }
            }
        }
        .navigationTitle("Trên thiết bị này").navigationBarTitleDisplayMode(.inline).tip("no-notifications")
        .task(id: phase) { if phase == .active { await look() } } // back from the iPhone's Settings
        .errorAlert($error)
    }

    private func look() async { permission = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus }

    private func turn(_ on: Bool) {
        busy = true
        run {
            defer { busy = false }
            if on, try await !UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { return await look() }
            try await session.setAlerts(on)
            await look()
        }
    }

    private func tryOne() async throws {
        let cameras: [Camera] = try await api.get("/api/cameras")
        let news = UNMutableNotificationContent()
        news.title = tr("Thông báo thử")
        news.body = tr("Khi có việc cần xem, iPhone báo như thế này. Chạm để mở camera.")
        news.sound = .default
        if let camera = cameras.first { news.userInfo = ["camera": camera.id] }
        trying = true
        // The person leaves the app to see it. iOS's own timer now and then never went off, so the app counts.
        let background = UIApplication.shared.beginBackgroundTask()
        defer { trying = false; UIApplication.shared.endBackgroundTask(background) }
        try? await Task.sleep(for: .seconds(5))
        try await UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: "try", content: news, trigger: nil))
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task { do { try await work() } catch { self.error = error } }
    }
}

/// Asks once, on the home screen, whether this iPhone should tell about alerts. Only where the server can really send them.
struct AlertsOffer: View {
    let api: API
    @Environment(Session.self) private var session
    @AppStorage("alertsOffered") private var answered = false
    @State private var error: Error?

    var body: some View {
        Group {
            if !answered, session.neverAsked, session.pushReady == true, !session.alertsOff {
                VStack(alignment: .leading, spacing: 12) {
                    Label("iPhone này chưa nhận cảnh báo", systemImage: "bell.slash").font(.headline)
                    Text("Bật để biết ngay khi trong nhà có việc, cả khi ứng dụng đang đóng.").font(.subheadline).foregroundStyle(Color.muted)
                    HStack {
                        Button { turnOn() } label: { Text("Bật thông báo").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
                        Button { answered = true } label: { Text("Để sau").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered).tint(.primary)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(16)
                .background(Color.card, in: .rect(cornerRadius: 18))
                .padding(.horizontal)
            }
        }
        .errorAlert($error)
    }

    private func turnOn() {
        Task {
            do {
                if try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { try await session.setAlerts(true) }
                answered = true
            } catch { self.error = error }
        }
    }
}

/// The cameras a notification is about, the flow that sent it, or the page it leads to.
struct Wanted: Equatable {
    var camera: String?
    var from: String?
    var take: Int? // the alert of the notification on which the person chose "Để tôi lo"
    var skip: Int? // the flow of the notification on which the person chose "Bỏ qua hôm nay"

    var link: String? // a page of the server

    /// Nil when there is nothing to open.
    nonisolated init?(_ info: [AnyHashable: Any], action: String = "") {
        camera = info["camera"] as? String
        from = info["from"] as? String
        take = action == "take" ? info["alert"] as? Int : nil
        skip = action == "skip" ? info["flow"] as? Int : nil
        link = (info["link"] as? String).flatMap { $0.hasPrefix("/") && !$0.hasPrefix("//") ? $0 : nil } // never another site
        if camera?.isEmpty != false, skip == nil, link == nil { return nil }
    }
}

/// Opens the camera of a tapped notification over whatever is on screen.
struct OpensWanted: ViewModifier {
    let api: API
    @Environment(Session.self) private var session
    @State private var opened: Camera?
    @State private var beside: Camera?
    @State private var skipping: Skippable?
    @State private var managing = false
    @State private var devices = false
    @Environment(\.openURL) private var openURL
    @State private var error: Error?
    @State private var taken: Error? // why the alert could not be taken, such as somebody else having done so

    func body(content: Content) -> some View {
        content
            .task(id: session.wanted) {
                guard let wanted = session.wanted else { return }
                if let link = wanted.link {
                    if link == "/#/manage" || link == "/#/settings/gadgets" { // the admin's pages: a notification can outlive the role
                        await session.refresh() // the role may have changed while the app was away
                        while session.user == nil { // a cold start without network: until the server answers
                            guard (try? await Task.sleep(for: .seconds(2))) != nil else { return }
                            await session.refresh()
                        }
                        if Task.isCancelled { return } // a newer tap took its place
                        if session.role == .admin {
                            await Session.closeEverything()
                            if link == "/#/manage" { managing = true } else { devices = true }
                        }
                    } else if let url = URL(string: link, relativeTo: api.base) { openURL(url) }
                    return session.wanted = nil
                }
                do {
                    if let id = wanted.skip {
                        let flow = try await flow(id)
                        await Session.closeEverything()
                        (skipping, session.wanted) = (flow, nil)
                        return
                    }
                    let cameras: [Camera] = try await api.get("/api/cameras")
                    guard let camera = cameras.first(where: { $0.id == wanted.camera }) else { return session.wanted = nil } // deleted, or no longer this person's to see
                    var refused: Error?
                    if let alert = wanted.take { do { try await api.perform("POST", "/api/alerts/\(alert)/take") } catch { refused = error } }
                    await Session.closeEverything()
                    taken = refused
                    (beside, opened) = (cameras.first { $0.id == wanted.from }, camera)
                    session.wanted = nil
                } catch where !error.isCancellation {
                    self.error = error
                    session.wanted = nil
                } catch {}
            }
            .fullScreenCover(item: $opened) { camera in
                NavigationStack {
                    CameraView(api: api, camera: camera, others: beside.map { [$0] } ?? [])
                        .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { opened = nil } } }
                        .errorAlert($taken)
                }
                .id(camera.id)
            }
            .sheet(item: $skipping) { SkipView(api: api, flow: $0) }
            .fullScreenCover(isPresented: $managing) {
                NavigationStack { ManageView(api: api).toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { managing = false } } } }
            }
            .fullScreenCover(isPresented: $devices) {
                NavigationStack { SettingsPage(api: api, now: .gadgets).toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { devices = false } } } }
            }
            .errorAlert($error)
    }

    /// Nil when it is gone, or no longer this person's to skip.
    private func flow(_ id: Int) async throws -> Skippable? {
        if session.role == .admin {
            let shelf: Flow.Shelf = try await api.get("/api/automations")
            return shelf.automations.first { $0.id == id }.map { Skippable(id: id, name: $0.name, skips: $0.skips) }
        }
        let kids: Children = try await api.get("/api/children")
        return kids.children.flatMap { $0.home ?? [] }.first { $0.id == id }.map { Skippable(id: id, name: $0.name, skips: $0.skips) }
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    var onToken: (Data) -> Void = { _ in }
    var onFailure: () -> Void = {}
    /// A tap can start the app, before there is a screen to tell.
    var onTap: ((Wanted) -> Void)? { didSet { if let tapped { onTap?(tapped); self.tapped = nil } } }
    private var tapped: Wanted?

    func application(_ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        UNUserNotificationCenter.current().setNotificationCategories(Set([("alert", "take", tr("Để tôi lo")), ("flow", "skip", tr("Bỏ qua hôm nay"))].map { kind, action, title in
            UNNotificationCategory(identifier: kind, actions: [UNNotificationAction(identifier: action, title: title, options: [.foreground, .authenticationRequired])], intentIdentifiers: [])
        }))
        // Sound on is a choice made in the app, so it also plays with the ring switch off, and beside the person's music.
        try? AVAudioSession.sharedInstance().setCategory(.playback, options: .mixWithOthers)
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) { onToken(token) }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) { onFailure() }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .list, .sound]) // the list too, for who misses the banner
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse, withCompletionHandler done: @escaping () -> Void) {
        if let wanted = Wanted(response.notification.request.content.userInfo, action: response.actionIdentifier) {
            Task { @MainActor in if let onTap { onTap(wanted) } else { tapped = wanted } }
        }
        done()
    }
}
