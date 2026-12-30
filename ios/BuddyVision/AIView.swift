import SwiftUI

/// The AI the house uses: whether this person's pictures may go there and, for admins, which model and key.
struct AIView: View {
    nonisolated private struct Setup: Decodable {
        var model: String
        var source: String // "app": entered here, "server": in the server's configuration, "": none
        var ending: String // the last characters of the key
    }

    let api: API
    @Environment(Session.self) private var session
    @State private var setup: Setup?
    @State private var model = ""
    @State private var key = ""
    @State private var busy = false
    @State private var saved = false
    @State private var removing = false
    @State private var error: Error?

    private static let models: [(String, LocalizedStringKey)] = [
        ("claude-opus-5-6", "Claude Opus 5.6, kỹ nhất"), ("claude-sonnet-5-6", "Claude Sonnet 5.6, cân bằng"), ("claude-haiku-5-5", "Claude Haiku 5.5, nhanh và rẻ nhất"),
    ]

    var body: some View {
        SoftForm {
            if !session.ai.isEmpty {
                Section {
                    Toggle("Cho phép gửi hình tới \(session.ai)", isOn: Binding(get: { session.user?.aiAllowed == true }, set: { on in
                        run { try await api.perform("PUT", "/api/ai-consent", ["allowed": on]); await session.refresh() }
                    }))
                } footer: {
                    Text("Dùng cho Trợ lý nhà, Rewind và các lời nhắc cần nhìn hình. Lời nhắc tự chạy khi có ít nhất một quản trị viên đồng ý.")
                }
            }
            if session.role == .admin { if let setup { editor(setup) } else { LoadingOrRetry { await load() } } }
        }
        .navigationTitle("Dịch vụ AI").navigationBarTitleDisplayMode(.inline).tip("assistant")
        .keepsTyped(setup.map { model != $0.model } == true || !key.isEmpty)
        .confirmationDialog("Xoá API key đã lưu?", isPresented: $removing, titleVisibility: .visible) {
            Button("Xoá key đã lưu", role: .destructive) {
                run { try await api.perform("DELETE", "/api/ai"); saved = false; await load(); await session.refresh() }
            }
        } message: { Text("AI sẽ tắt, trừ khi máy chủ có key riêng trong cấu hình.") }
        .task { if session.role == .admin { await load() } }
        .errorAlert($error)
    }

    @ViewBuilder
    private func editor(_ setup: Setup) -> some View {
        Section {
            Label(setup.source == "app" ? "Đã có API key, lưu ở đây." : setup.source.isEmpty ? "AI đang tắt vì chưa có API key." : "Đã có API key trong cấu hình máy chủ.",
                  systemImage: setup.source.isEmpty ? "moon.zzz" : "checkmark.circle")
            Picker("Model AI", selection: $model) {
                ForEach(Self.models, id: \.0) { Text($0.1).tag($0.0) }
                if !Self.models.contains(where: { $0.0 == setup.model }) { Text(verbatim: setup.model).tag(setup.model) }
            }
            VStack(alignment: .leading, spacing: 4) {
                SecureField("API key", text: $key, prompt: Text(verbatim: setup.ending.isEmpty ? "API key" : "••••\(setup.ending)"))
                    .textInputAutocapitalization(.never).autocorrectionDisabled().frame(minHeight: 34)
                if !setup.source.isEmpty { Text("Để trống nếu chỉ đổi model.").font(.subheadline).foregroundStyle(Color.muted) }
            }
            Button {
                run {
                    try await api.perform("PUT", "/api/ai", ["model": model, "key": key.trimmingCharacters(in: .whitespacesAndNewlines)])
                    (key, saved) = ("", true)
                    await load()
                    await session.refresh()
                }
            } label: { Text("Thử và lưu").frame(maxWidth: .infinity, minHeight: 30) }
            .prominent().disabled(busy || setup.source.isEmpty && key.isEmpty)
            if busy { ProgressView("Đang thử với Claude") }
            if saved {
                Label(session.user?.aiAllowed == true ? "Đã thử và lưu. AI trả lời được." : "Đã thử, key dùng được, và đã lưu. Hãy bật Cho phép gửi hình để dùng AI.", systemImage: "checkmark.circle.fill")
            }
            if setup.source == "app" { Button("Xoá key đã lưu", role: .destructive) { removing = true }.disabled(busy).removes() }
        } header: {
            TipHeader("Dịch vụ AI", "key")
        } footer: {
            VStack(alignment: .leading, spacing: 8) {
                Text("Chi phí tính vào tài khoản Claude của bạn. Máy chủ lưu key ở dạng mã hoá.")
                Link("Lấy API key", destination: URL(string: "https://platform.claude.com/settings/keys")!)
            }
        }
    }

    private func load() async {
        do {
            let fresh: Setup = try await api.get("/api/ai")
            (setup, model) = (fresh, fresh.model)
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
        }
    }
}

/// The card in this server that finds people in the place of the processor. The server fetches what it needs by itself.
struct ChipView: View {
    nonisolated struct Chip: Codable {
        var state: String // none, other, kept, fetching, starting, works or failed
        var problem = "" // why it failed, in words
        var ready = true // false when this server can't look for people at all
        var tookMs = 0 // for one picture, lately

        var busy: Bool { ["fetching", "starting"].contains(state) }
        var title: String {
            switch state {
            case "other", "kept": tr("Chưa dùng được")
            case "fetching": tr("Đang tải tệp từ Hailo")
            case "starting": tr("Đang khởi động")
            case "works": tr("Đang chạy")
            case "failed": tr("Không chạy")
            default: tr("Không có chip")
            }
        }
        var symbol: String {
            switch state {
            case "fetching", "starting": "clock"
            case "works": "checkmark.circle.fill"
            case "failed": "exclamationmark.triangle.fill"
            default: "minus.circle"
            }
        }
        var words: String {
            switch state {
            case "other": tr("Máy chủ có một chip Hailo khác loại. App mới dùng được Hailo-8. Bộ xử lý của máy chủ vẫn tìm người như thường.")
            case "kept": tr("Máy chủ có chip Hailo-8, nhưng hệ điều hành chưa giao chip cho app. Bộ xử lý của máy chủ vẫn tìm người như thường.")
            case "fetching", "starting", "failed": tr("Trong lúc đó, bộ xử lý của máy chủ vẫn tìm người như thường.")
            case "works": tr("Chip Hailo-8 đang tìm người trong hình.")
            default: ready ? tr("Bộ xử lý của máy chủ đang tìm người trong hình. Bạn không cần làm gì thêm.") : tr("Bản máy chủ này chưa có phần tìm người.")
            }
        }
    }

    let api: API
    @State private var chip: Chip?
    @State private var trying = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let chip {
                Section {
                    Label(chip.title, systemImage: chip.symbol).font(.headline)
                    if chip.tookMs > 0, !chip.busy { LabeledContent("Mỗi ảnh mất", value: tr("\((Double(chip.tookMs) / 1000).formatted(.number.precision(.fractionLength(0 ... 2)))) giây")) }
                    if !chip.problem.isEmpty { Text(chip.problem).foregroundStyle(Color.alertText) }
                    if chip.state == "failed" { Button("Thử lại", systemImage: "arrow.clockwise", action: again).disabled(trying) }
                } footer: { Text(chip.words) }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Chip AI").navigationBarTitleDisplayMode(.inline).tip("ai-chip")
        .task(id: chip?.busy) {
            if chip == nil { await load() }
            while chip?.busy == true, (try? await Task.sleep(for: .seconds(2))) != nil { await load() }
        }
        .errorAlert($error)
    }

    private func load() async {
        do { chip = try await api.get("/api/chip") } catch where !error.isCancellation { if chip == nil { self.error = error } } catch {} // while it is busy the next try is near
    }

    private func again() {
        trying = true
        Task {
            defer { trying = false }
            do { try await api.perform("POST", "/api/chip/try"); await load() } catch where !error.isCancellation { self.error = error } catch {}
        }
    }
}
