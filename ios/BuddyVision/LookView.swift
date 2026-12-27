import PhotosUI
import SwiftUI

/// iOS keeps the language of each app in Settings, and opens the app again in the new one.
struct LanguageRow: View {
    var body: some View {
        Link(destination: URL(string: UIApplication.openSettingsURLString)!) {
            LabeledContent { Text(verbatim: appLanguage == "en" ? "English" : "Tiếng Việt") } label: { Label("Ngôn ngữ (Language)", systemImage: "globe") }
        }
        .accessibilityHint("Mở Cài đặt của iPhone để đổi")
    }
}

/// The look of the app for one person: language, light or dark, logo and colour.
struct LookView: View {
    @Environment(Session.self) private var session
    @State private var photo: PhotosPickerItem?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section {
                LanguageRow()
                HStack(spacing: 14) {
                    LogoView(own: session.layout.logo, size: 52)
                    VStack(alignment: .leading) {
                        PhotosPicker("Chọn logo", selection: $photo, matching: .images)
                        if session.layout.logo != nil { Button("Dùng logo gốc") { save { $0.logo = nil } } }
                    }
                    .buttonStyle(.borderless).frame(minHeight: 44)
                }
                Picker("Chế độ sáng tối", selection: binding(\.theme)) {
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
        }
        .navigationTitle("Giao diện").tip("personal")
        .navigationBarTitleDisplayMode(.inline)
        .onChange(of: photo) { _, picked in
            guard let picked else { return }
            photo = nil
            Task {
                guard let data = try? await picked.loadTransferable(type: Data.self), let small = Self.smallLogo(data) else {
                    error = APIError(code: "logo", message: tr("Không đọc được ảnh này. Hãy chọn ảnh khác."))
                    return
                }
                save { $0.logo = small }
            }
        }
        .errorAlert($error)
    }

    /// Fits any picture inside 256 pixels, so it stays sharp and light.
    private static func smallLogo(_ data: Data) -> Data? {
        guard let picture = UIImage(data: data), picture.size.width > 0, picture.size.height > 0 else { return nil }
        let scale = 256 / max(picture.size.width, picture.size.height)
        let size = CGSize(width: picture.size.width * scale, height: picture.size.height * scale)
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        return UIGraphicsImageRenderer(size: CGSize(width: 256, height: 256), format: format).pngData { _ in
            picture.draw(in: CGRect(origin: CGPoint(x: (256 - size.width) / 2, y: (256 - size.height) / 2), size: size))
        }
    }

    private func binding(_ key: WritableKeyPath<Layout, String>) -> Binding<String> {
        Binding(get: { session.layout[keyPath: key] }, set: { value in save { $0[keyPath: key] = value } })
    }

    private func save(_ change: @escaping (inout Layout) -> Void) {
        Task { do { try await session.arrange(change) } catch { self.error = error } }
    }
}
