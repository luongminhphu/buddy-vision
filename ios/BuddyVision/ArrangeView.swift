import SwiftUI

/// Lets each person arrange the app: what is on the home screen, the tabs, the cameras, the look.
struct ArrangeView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera] = []
    @State private var error: Error?

    private static let sections = ["map": ("Bản đồ nhà", "cube.transparent"), "assistant": ("Trợ lý Nhà", "bubble.left.and.text.bubble.right"),
                                   "cameras": ("Camera", "web.camera"), "events": ("Vừa xảy ra", "clock")]
    private static let tabs = ["home": ("Nhà", "house"), "cameras": ("Camera", "web.camera"), "events": ("Sự kiện", "clock")]

    var body: some View {
        SoftList {
            Section {
                ForEach(session.layout.home, id: \.self) { row("home:\($0)", Self.sections[$0]) }
                    .onMove { from, to in save { $0.home.move(fromOffsets: from, toOffset: to) } }
            } header: {
                Text("Màn hình Nhà")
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
            Section("Giao diện") {
                Picker("Sáng tối", selection: binding(\.theme)) {
                    Text("Theo máy").tag("system")
                    Text("Sáng").tag("light")
                    Text("Tối").tag("dark")
                }
                Picker("Ô camera", selection: binding(\.tile)) {
                    Text("Lớn").tag("large")
                    Text("Nhỏ").tag("compact")
                }
                VStack(alignment: .leading) {
                    Text("Màu nhấn")
                    HStack {
                        ForEach(Accent.allCases) { accent in
                            Button { save { $0.accent = accent.rawValue } } label: {
                                Diamond().fill(accent.color).frame(width: 44, height: 44)
                                    .overlay { if session.layout.accent == accent.rawValue { Image(systemName: "checkmark").font(.headline).foregroundStyle(Color.onAccent) } }
                                    .frame(width: 48, height: 48)
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel(accent.label)
                            .accessibilityAddTraits(session.layout.accent == accent.rawValue ? .isSelected : [])
                        }
                    }
                }
            }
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
            Button("Về cách sắp xếp ban đầu") { save { $0 = Layout() } }.disabled(session.layout == Layout())
        }
        .environment(\.editMode, .constant(.active)) // shows the drag handles at once
        .navigationTitle("Cá nhân hoá")
        .navigationBarTitleDisplayMode(.inline)
        .task { cameras = (try? await api.get("/api/cameras")) ?? [] }
        .errorAlert($error)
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

    private func binding(_ key: WritableKeyPath<Layout, String>) -> Binding<String> {
        Binding(get: { session.layout[keyPath: key] }, set: { value in save { $0[keyPath: key] = value } })
    }

    private func save(_ change: @escaping (inout Layout) -> Void) {
        Task { do { try await session.arrange(change) } catch { self.error = error } }
    }
}
