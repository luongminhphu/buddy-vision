import SwiftUI

/// Something in the house needs a look. Everyone sees it, and who is taking care of it.
struct AlertCard: View {
    let alert: HouseAlert
    var open: () -> Void
    var take: (Bool) async -> Void
    var child: (() -> Void)? // where the child has been, for an alert about one
    @State private var busy = false

    var body: some View {
        let taken = !alert.takenBy.isEmpty
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 12) {
                Image(systemName: Watch.symbol(alert.kind)).font(.title2).frame(width: 32).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text(alert.text).font(.headline)
                    Text(taken ? alert.mine == true ? tr("Bạn đang lo việc này") : tr("\(alert.takenBy) đang lo việc này") : tr("\(alert.date.formatted(.relative(presentation: .named))), camera \(alert.cameraName)"))
                        .font(.subheadline).foregroundStyle(taken ? Color.primary : Color.muted)
                }
            }
            .accessibilityElement(children: .combine)
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 12) { buttons(taken) }
                VStack(alignment: .leading, spacing: 12) { buttons(taken) }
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
                Label("Để tôi lo", systemImage: "hand.raised.fill").frame(maxWidth: .infinity, minHeight: 30)
            }
            .prominent().disabled(busy)
        }
        if alert.mine == true {
            Button { busy = true; Task { await take(false); busy = false } } label: { Text("Tôi không lo nữa").frame(maxWidth: .infinity, minHeight: 30) }
                .buttonStyle(.bordered).tint(.primary).disabled(busy)
        }
        Button(action: open) { Text((alert.fromCameraId ?? "").isEmpty ? "Xem camera" : "Xem cả hai camera").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered).tint(.primary)
        if let child { Button(action: child) { Label("Hành trình của bé", systemImage: "figure.child").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered).tint(.primary) }
    }
}

struct GuardView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var watches: [Watch]?
    @State private var gadgets: [Gadget] = []
    @State private var cameras: [Camera] = []
    @State private var editing: Watch?
    @State private var error: Error?

    var body: some View {
        SoftList {
            Section {
                if let watches {
                    ForEach(watches) { WatchRow(api: api, watch: $0, gadgets: gadgets, error: $error, edit: { editing = $0 }, done: load) }
                    if session.role == .admin {
                        Button("Thêm lời nhắc", systemImage: "plus") { editing = Watch(cameraId: cameras.first?.id ?? "") }.disabled(cameras.isEmpty)
                    } else if watches.isEmpty {
                        Text("Quản trị viên chưa đặt lời nhắc nào.").foregroundStyle(Color.muted)
                    }
                } else {
                    LoadingOrRetry { await load() }
                }
            }
            Section { NavigationLink("Nhắc khi mưa nằm ở Tự động hoá") { SettingsPage(api: api, now: .weather) } }
        }
        .navigationTitle("Lời nhắc").tip("reminders")
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { WatchForm(api: api, cameras: cameras, gadgets: gadgets, watch: $0) }
        .task { await load() }
        .errorAlert($error)
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            gadgets = (try? await api.get("/api/gadgets")) ?? gadgets // an older server has none
            watches = (try await api.get("/api/watches") as [Watch]).filter { $0.kind != "laundry" }
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

/// One reminder, and what an admin can do with it.
struct WatchRow: View {
    let api: API
    var watch: Watch
    var gadgets: [Gadget]
    @Binding var error: Error?
    var edit: (Watch) -> Void
    var done: () async -> Void
    @Environment(Session.self) private var session
    @State private var removing = false

    var body: some View {
        HStack {
            Image(systemName: Watch.symbol(watch.kind)).foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(watch.name).font(.headline)
                Text(watch.enabled ? watch.summary + switched : tr("Đang tắt")).fixedSize(horizontal: false, vertical: true).font(.subheadline).foregroundStyle(Color.muted)
            }
            Spacer()
            if session.role == .admin {
                Menu {
                    Button("Sửa", systemImage: "pencil") { edit(watch) }
                    Button(watch.enabled ? "Tạm tắt" : "Bật lại", systemImage: watch.enabled ? "pause" : "play") {
                        var next = watch
                        next.enabled.toggle()
                        run { try await api.perform("PUT", "/api/watches/\(watch.id)", next) }
                    }
                    Button("Xoá", systemImage: "trash", role: .destructive) { removing = true }
                } label: {
                    Label("Tuỳ chọn cho \(watch.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                }
            }
        }
        .confirmationDialog("Xoá lời nhắc \(watch.name)?", isPresented: $removing, titleVisibility: .visible) {
            Button("Xoá lời nhắc", role: .destructive) { run { try await api.perform("DELETE", "/api/watches/\(watch.id)") } }
        }
    }

    private var switched: String {
        (watch.switches ?? []).compactMap { one in gadgets.first { $0.id == one.gadget }.map { tr(", bật \($0.name)") } }.joined()
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await done()
        }
    }
}

struct WatchForm: View {
    let api: API
    let cameras: [Camera]
    var gadgets: [Gadget] = []
    @State var watch: Watch
    @State private var original: Watch?
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    if watch.kind != "laundry" {
                        Picker("Trông chừng", selection: $watch.kind) {
                            ForEach(Watch.kinds.filter { $0 != "route" || cameras.count > 1 }, id: \.self) { Label(Watch.label($0), systemImage: Watch.symbol($0)).tag($0) }
                        }
                    }
                    LabeledContent(watch.looks || watch.kind == "route" || watch.kind == "laundry" ? "Tên gọi" : "Khu vực") {
                        TextField(example, text: $watch.name).multilineTextAlignment(.trailing)
                    }
                    if watch.kind == "route" {
                        Picker("Thấy ở camera", selection: Binding(get: { watch.fromCameraId ?? "" }, set: { watch.fromCameraId = $0 })) { ForEach(cameras) { Text($0.name).tag($0.id) } }
                    }
                    Picker(watch.kind == "route" ? "Rồi tới camera" : watch.kind == "laundry" ? "Nhìn đồ phơi từ" : "Nhìn từ camera", selection: $watch.cameraId) { ForEach(watch.kind == "laundry" ? dry : cameras) { Text($0.name).tag($0.id) } }
                    if watch.kind == "laundry", dry.count > 1 {
                        Picker("Nhìn mưa từ", selection: Binding(get: { watch.fromCameraId == watch.cameraId ? "" : watch.fromCameraId ?? "" }, set: { watch.fromCameraId = $0 })) {
                            Text("Cùng camera").tag("")
                            ForEach(dry.filter { $0.id != watch.cameraId }) { Text($0.name).tag($0.id) }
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
                        DatePicker("Từ", selection: wallTime($watch.from), displayedComponents: .hourAndMinute)
                        DatePicker("Đến", selection: wallTime($watch.to), displayedComponents: .hourAndMinute)
                    }
                }
                SwitchingRows(watch: $watch, gadgets: gadgets)
            }
            .navigationTitle(watch.kind == "laundry" ? "Nhắc khi mưa" : watch.id == 0 ? "Thêm lời nhắc" : "Sửa lời nhắc")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    SaveButton(busy: busy) {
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
                    .disabled(watch.kind == "route" && watch.fromCameraId == watch.cameraId)
                }
            }
            .cancels(original != nil && watch != original, busy: busy)
            .onChange(of: watch.kind) {
                guard watch.kind == "route" else { return }
                if !(1 ... 60).contains(watch.minutes) || watch.id == 0 { watch.minutes = 5 }
                if (watch.fromCameraId ?? "").isEmpty { watch.fromCameraId = cameras.first { $0.id != watch.cameraId }?.id }
            }
            .errorAlert($error)
        }
        .onAppear { original = original ?? watch }
    }

    /// Rain is only seen outside. What was chosen before stays to choose.
    private var dry: [Camera] {
        cameras.filter { $0.environment != "indoor" || original?.kind == "laundry" && [original?.cameraId, original?.fromCameraId].contains($0.id) }
    }

    private var example: String {
        switch watch.kind {
        case "door": tr("Cổng")
        case "shutter": tr("Cửa cuốn trước")
        case "light": tr("Đèn sân")
        case "delivery": tr("Trước cổng")
        case "route": tr("Từ cổng vào sân")
        case "laundry": tr("Dây phơi")
        default: tr("Sân sau")
        }
    }

    private var privacy: String {
        switch watch.kind {
        case "person": tr("Dùng tính năng phát hiện người của camera, không gửi ảnh đi đâu.")
        case "route": tr("Hai camera phải tự nhận ra người. Khi máy chủ có AI, hai ảnh được gửi tới dịch vụ AI để so quần áo và dáng người, không nhận diện khuôn mặt. Không có AI thì chỉ dựa vào thời gian, nên hai người khác nhau cũng có thể bị báo.")
        case "laundry": tr("Camera cần nhìn rõ chỗ phơi. Ảnh được gửi tới dịch vụ AI mỗi 15 phút để xem có đồ không, và mỗi 3 phút khi có đồ để xem có mưa không. App chỉ biết khi mưa đã rơi và có thể nhầm, nhất là khi trời tối.")
        case "delivery": tr("Khi camera thấy chuyển động, một ảnh được gửi tới dịch vụ AI. AI có thể nhầm người giao hàng với khách.")
        default: tr("Mỗi 5 phút, một ảnh được gửi tới dịch vụ AI. Camera cần nhìn rõ chỗ này. AI có thể nhầm, nên đừng dùng thay cho báo động. Khoảng giờ ngắn giúp giảm chi phí AI.")
        }
    }
}

/// The server keeps wall-clock text such as "22:00", so it means the same on every phone.
func wallTime(_ text: Binding<String>) -> Binding<Date> {
    Binding {
        let parts = text.wrappedValue.split(separator: ":").compactMap { Int($0) }
        return Calendar.current.date(bySettingHour: parts.first ?? 0, minute: parts.last ?? 0, second: 0, of: Date()) ?? Date()
    } set: {
        let parts = Calendar.current.dateComponents([.hour, .minute], from: $0)
        text.wrappedValue = String(format: "%02d:%02d", parts.hour ?? 0, parts.minute ?? 0)
    }
}
