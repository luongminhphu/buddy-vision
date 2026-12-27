import SwiftUI

/// Lets each person arrange the app: what is on the home screen, the tabs, the cameras.
struct ArrangeView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera] = []
    @State private var unlisted = false
    @State private var resetting = false
    @State private var error: Error?

    private static let sections = ["map": (tr("Bản đồ nhà"), "cube.transparent"), "assistant": (tr("Trợ lý nhà"), "bubble.left.and.text.bubble.right"),
                                   "cameras": (tr("Camera"), "web.camera"), "events": (tr("Vừa xảy ra"), "clock")]
    private static let tabs = ["home": (tr("Nhà"), "house"), "cameras": (tr("Camera"), "web.camera"), "events": (tr("Sự kiện"), "clock")]

    var body: some View {
        SoftList {
            Section {
                ForEach(session.layout.home, id: \.self) { row("home:\($0)", Self.sections[$0]) }
                    .onMove { from, to in save { $0.home.move(fromOffsets: from, toOffset: to) } }
            } header: {
                Text("Màn hình nhà")
            } footer: {
                Text("Kéo tay nắm bên phải để đổi thứ tự. Tắt mục bạn không dùng.")
            }
            Section {
                ForEach(session.layout.tabs, id: \.self) { row("tab:\($0)", Self.tabs[$0], locked: session.layout.shownTabs == [$0]) }
                    .onMove { from, to in save { $0.tabs.move(fromOffsets: from, toOffset: to) } }
            } header: {
                Text("Thanh điều hướng")
            } footer: {
                Text("Mục đầu tiên mở khi bạn vào ứng dụng.")
            }
            if unlisted { Section("Thứ tự camera") { RetryRow(text: "Chưa tải được các camera") { await load() } } }
            if cameras.count > 1 {
                Section("Thứ tự camera") {
                    ForEach(session.layout.sorted(cameras)) { Text($0.name) }
                        .onMove { from, to in
                            var ids = session.layout.sorted(cameras).map(\.id)
                            ids.move(fromOffsets: from, toOffset: to)
                            save { $0.cameras = ids }
                        }
                }
            }
            Button("Về cách sắp xếp ban đầu") { resetting = true }.confirmationDialog("Đặt lại toàn bộ cách sắp xếp và giao diện? Logo của bạn được giữ nguyên.", isPresented: $resetting, titleVisibility: .visible) {
                Button("Đặt lại", role: .destructive) { save { [logo = session.layout.logo] in $0 = Layout(logo: logo) } }.removes()
            }
            .disabled(session.layout == Layout(logo: session.layout.logo))
        }
        .environment(\.editMode, .constant(.active)) // shows the drag handles at once
        .navigationTitle("Sắp xếp")
        .navigationBarTitleDisplayMode(.inline)
        .task { await load() }
        .errorAlert($error)
    }

    private func load() async {
        do { cameras = try await api.get("/api/cameras"); unlisted = false } catch { unlisted = !error.isCancellation }
    }

    private func row(_ key: String, _ item: (String, String)?, locked: Bool = false) -> some View {
        Toggle(isOn: Binding(get: { !session.layout.hidden.contains(key) }, set: { shown in
            save { layout in
                layout.hidden.removeAll { $0 == key }
                if !shown { layout.hidden.append(key) }
            }
        })) {
            Label(item?.0 ?? "", systemImage: item?.1 ?? "square")
        }
        .disabled(locked) // the last tab stays
    }

    private func save(_ change: @escaping (inout Layout) -> Void) {
        Task { do { try await session.arrange(change) } catch { self.error = error } }
    }
}
