import AVFoundation
import SwiftUI
import UserNotifications

/// Something in the house needs a look. Everyone sees it, and who is taking care of it.
struct AlertCard: View {
    let alert: HouseAlert
    var open: () -> Void
    var take: (Bool) async -> Void
    @State private var busy = false

    var body: some View {
        let taken = !alert.takenBy.isEmpty
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 12) {
                Image(systemName: Watch.symbol(alert.kind)).font(.title2).frame(width: 32).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(alert.text).font(.headline)
                    Text(taken ? "\(alert.mine == true ? "Bạn" : alert.takenBy) đang lo việc này" : "\(alert.date.formatted(.relative(presentation: .named))), camera \(alert.cameraName)")
                        .font(.subheadline).foregroundStyle(taken ? Color.primary : Color.muted)
                }
            }
            .accessibilityElement(children: .combine)
            ViewThatFits(in: .horizontal) {
                HStack { buttons(taken) }
                VStack(alignment: .leading) { buttons(taken) }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(16)
        .background(taken ? AnyShapeStyle(Color.card) : AnyShapeStyle(Color(light: 0xFBF2E0, dark: 0x3B3529)), in: .rect(cornerRadius: 18))
    }

    @ViewBuilder
    private func buttons(_ taken: Bool) -> some View {
        if !taken {
            Button { busy = true; Task { await take(true); busy = false } } label: {
                Label("Để tôi lo", systemImage: "hand.raised.fill").frame(minHeight: 30)
            }
            .prominent().disabled(busy)
        }
        if alert.mine == true {
            Button { busy = true; Task { await take(false); busy = false } } label: { Text("Nhờ người khác").frame(minHeight: 30) }
                .buttonStyle(.bordered).tint(.primary).disabled(busy)
        }
        Button(action: open) { Text((alert.fromCameraId ?? "").isEmpty ? "Xem camera" : "Xem cả hai camera").frame(minHeight: 30) }.buttonStyle(.bordered).tint(.primary)
    }
}

struct GuardView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(\.openURL) private var openURL
    @State private var watches: [Watch]?
    @State private var past: [HouseAlert] = []
    @State private var cameras: [Camera] = []
    @State private var editing: Watch?
    @State private var removing: Watch?
    @State private var permission = UNAuthorizationStatus.notDetermined
    @State private var error: Error?

    var body: some View {
        SoftList {
            Section {
                if let watches {
                    ForEach(watches) { row($0) }
                    if session.role == .admin {
                        Button("Thêm lời nhắc", systemImage: "plus") { editing = Watch(cameraId: cameras.first?.id ?? "") }.disabled(cameras.isEmpty)
                    } else if watches.isEmpty {
                        Text("Quản trị viên chưa đặt lời nhắc nào.").foregroundStyle(Color.muted)
                    }
                } else {
                    LoadingOrRetry { await load() }
                }
            } footer: {
                Text("Nhắc cả nhà khi cửa mở quá lâu, đèn còn sáng, có người, có người đi từ camera này sang camera khác, có thể có người giao hàng hoặc trời mưa khi đồ còn phơi.")
            }
            if !session.isDemo { notifications }
            if !past.isEmpty {
                Section("Cảnh báo gần đây") {
                    ForEach(past) { alert in
                        VStack(alignment: .leading) {
                            Text(alert.text)
                            Text(alert.date.formatted(.relative(presentation: .named)) + (alert.takenBy.isEmpty ? "" : ", \(alert.takenBy) đã lo"))
                                .font(.subheadline).foregroundStyle(Color.muted)
                        }
                    }
                }
            }
        }
        .navigationTitle("Giữ nhà")
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { WatchForm(api: api, cameras: cameras, watch: $0) }
        .confirmationDialog("Xoá lời nhắc \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { watch in
            Button("Xoá lời nhắc", role: .destructive) { run { try await api.perform("DELETE", "/api/watches/\(watch.id)") } }
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func row(_ watch: Watch) -> some View {
        HStack {
            Image(systemName: Watch.symbol(watch.kind)).foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(watch.name).font(.headline)
                Text(watch.enabled ? watch.summary : "Đang tắt").fixedSize(horizontal: false, vertical: true).font(.subheadline).foregroundStyle(Color.muted)
            }
            Spacer()
            if session.role == .admin {
                Menu {
                    Button("Sửa", systemImage: "pencil") { editing = watch }
                    Button(watch.enabled ? "Tạm tắt" : "Bật lại", systemImage: watch.enabled ? "pause" : "play") {
                        var next = watch
                        next.enabled.toggle()
                        run { try await api.perform("PUT", "/api/watches/\(watch.id)", next) }
                    }
                    Button("Xoá", systemImage: "trash", role: .destructive) { removing = watch }
                } label: {
                    Label("Tuỳ chọn cho \(watch.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                }
            }
        }
    }

    private var notifications: some View {
        Section {
            switch permission {
            case .notDetermined:
                Button("Bật thông báo", systemImage: "bell.badge") {
                    run {
                        if try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { UIApplication.shared.registerForRemoteNotifications() }
                    }
                }
            case .denied:
                Button("Mở Cài đặt để bật thông báo", systemImage: "gear") { openURL(URL(string: UIApplication.openNotificationSettingsURLString)!) }
            default:
                Label("Đã bật thông báo", systemImage: "checkmark.circle.fill")
            }
        } header: {
            Text("Trên iPhone này")
        } footer: {
            if permission == .authorized, session.pushReady == false {
                Text("Máy chủ chưa cài đặt thông báo đẩy, nên cảnh báo chỉ hiện khi bạn mở ứng dụng.")
            } else {
                Text("iPhone báo khi có việc cần xem, khi camera mất kết nối quá 2 phút và khi camera hoạt động lại.")
            }
        }
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            watches = try await api.get("/api/watches")
            let alerts: [HouseAlert] = try await api.get("/api/alerts")
            past = Array(alerts.filter { $0.endedAt > 0 }.prefix(10))
        } catch where !error.isCancellation { self.error = error } catch {}
        // Last, because iOS can take long to answer this.
        if !session.isDemo { permission = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}

struct WatchForm: View {
    let api: API
    let cameras: [Camera]
    @State var watch: Watch
    @State private var original: Watch?
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    Picker("Trông chừng", selection: $watch.kind) {
                        ForEach(Watch.kinds.filter { $0 != "route" || cameras.count > 1 }, id: \.self) { Label(Watch.label($0), systemImage: Watch.symbol($0)).tag($0) }
                    }
                    LabeledContent(watch.looks || watch.kind == "route" || watch.kind == "laundry" ? "Tên gọi" : "Khu vực") {
                        TextField(example, text: $watch.name).multilineTextAlignment(.trailing)
                    }
                    if watch.kind == "route" {
                        Picker("Thấy ở camera", selection: Binding(get: { watch.fromCameraId ?? "" }, set: { watch.fromCameraId = $0 })) { ForEach(cameras) { Text($0.name).tag($0.id) } }
                    }
                    Picker(watch.kind == "route" ? "Rồi tới camera" : watch.kind == "laundry" ? "Nhìn đồ phơi từ" : "Nhìn từ camera", selection: $watch.cameraId) { ForEach(cameras) { Text($0.name).tag($0.id) } }
                    if watch.kind == "laundry", cameras.count > 1 {
                        Picker("Nhìn mưa từ", selection: Binding(get: { watch.fromCameraId == watch.cameraId ? "" : watch.fromCameraId ?? "" }, set: { watch.fromCameraId = $0 })) {
                            Text("Cùng camera").tag("")
                            ForEach(cameras.filter { $0.id != watch.cameraId }) { Text($0.name).tag($0.id) }
                        }
                    }
                } footer: {
                    Text(privacy)
                }
                Section {
                    if watch.kind == "route" {
                        Picker("Cách nhau nhiều nhất", selection: $watch.minutes) {
                            ForEach(Array(Set([1, 2, 5, 10, 15, 30, 60, watch.minutes])).sorted(), id: \.self) { Text("\($0) phút").tag($0) }
                        }
                    }
                    if watch.looks {
                        Picker(watch.kind == "light" ? "Nhắc khi bật quá" : "Nhắc khi mở quá", selection: $watch.minutes) {
                            ForEach(Array(Set([0, 5, 15, 30, 60, 120, watch.minutes])).sorted(), id: \.self) { Text($0 == 0 ? "Ngay khi thấy" : "\($0) phút").tag($0) }
                        }
                    }
                    Toggle("Chỉ trong khoảng giờ", isOn: Binding(get: { !watch.from.isEmpty }, set: { (watch.from, watch.to) = $0 ? watch.kind == "laundry" ? ("08:00", "18:00") : ("22:00", "06:00") : ("", "") }))
                    if !watch.from.isEmpty {
                        DatePicker("Từ", selection: time($watch.from), displayedComponents: .hourAndMinute)
                        DatePicker("Đến", selection: time($watch.to), displayedComponents: .hourAndMinute)
                    }
                }
            }
            .navigationTitle(watch.id == 0 ? "Thêm lời nhắc" : "Sửa lời nhắc")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Lưu") {
                        if watch.name.trimmingCharacters(in: .whitespaces).isEmpty { watch.name = example } // the grey name is a real offer
                        busy = true
                        Task {
                            defer { busy = false }
                            do {
                                try await api.perform(watch.id == 0 ? "POST" : "PUT", watch.id == 0 ? "/api/watches" : "/api/watches/\(watch.id)", watch)
                                dismiss()
                            } catch { self.error = error }
                        }
                    }
                    .disabled(busy || watch.kind == "route" && watch.fromCameraId == watch.cameraId)
                }
            }
            .onChange(of: watch.kind) {
                if watch.kind == "laundry" { (watch.fromCameraId, watch.from, watch.to) = ("", "08:00", "18:00") }
                guard watch.kind == "route" else { return }
                if !(1 ... 60).contains(watch.minutes) || watch.id == 0 { watch.minutes = 5 }
                if (watch.fromCameraId ?? "").isEmpty { watch.fromCameraId = cameras.first { $0.id != watch.cameraId }?.id }
            }
            .errorAlert($error)
        }
        .onAppear { original = original ?? watch }
        .interactiveDismissDisabled(original != nil && watch != original) // a swipe must not throw typed changes away
    }

    private var example: String {
        switch watch.kind {
        case "door": "Cổng"
        case "shutter": "Cửa cuốn trước"
        case "light": "Đèn sân"
        case "delivery": "Trước cổng"
        case "route": "Từ cổng vào sân"
        case "laundry": "Dây phơi"
        default: "Sân sau"
        }
    }

    private var privacy: String {
        switch watch.kind {
        case "person": "Dùng tính năng phát hiện người của camera, không gửi ảnh đi đâu."
        case "route": "Hai camera phải tự nhận ra người. Khi máy chủ có AI, hai ảnh được gửi tới dịch vụ AI để so quần áo và dáng người, không nhận diện khuôn mặt. Không có AI thì chỉ dựa vào thời gian, nên hai người khác nhau cũng có thể bị báo."
        case "laundry": "Camera cần nhìn rõ chỗ phơi. Ảnh được gửi tới dịch vụ AI mỗi 15 phút để xem có đồ không, và mỗi 3 phút khi có đồ để xem có mưa không. App chỉ biết khi mưa đã rơi và có thể nhầm, nhất là khi trời tối."
        case "delivery": "Khi camera thấy chuyển động, một ảnh được gửi tới dịch vụ AI. AI có thể nhầm người giao hàng với khách."
        default: "Mỗi 5 phút, một ảnh được gửi tới dịch vụ AI. Camera cần nhìn rõ chỗ này. AI có thể nhầm, nên đừng dùng thay cho báo động. Khoảng giờ ngắn giúp giảm chi phí AI."
        }
    }

    /// The server keeps wall-clock text such as "22:00", so it means the same on every phone.
    private func time(_ text: Binding<String>) -> Binding<Date> {
        Binding {
            let parts = text.wrappedValue.split(separator: ":").compactMap { Int($0) }
            return Calendar.current.date(bySettingHour: parts.first ?? 0, minute: parts.last ?? 0, second: 0, of: Date()) ?? Date()
        } set: {
            let parts = Calendar.current.dateComponents([.hour, .minute], from: $0)
            text.wrappedValue = String(format: "%02d:%02d", parts.hour ?? 0, parts.minute ?? 0)
        }
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    var onToken: (Data) -> Void = { _ in }

    func application(_ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        // Sound on is a choice made in the app, so it also plays with the ring switch off, and beside the person's music.
        try? AVAudioSession.sharedInstance().setCategory(.playback, options: .mixWithOthers)
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) { onToken(token) }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .sound])
    }
}
