import SwiftUI

/// The home's own domain and the public address the server keeps it pointed at.
nonisolated struct PublicAddress: Decodable {
    var possible: Bool // the server has a token for Cloudflare
    var on: Bool
    var domain, ip, error: String
    var checkedAt, changedAt: Int // 0 for never
    var token: String? // "app": entered here, "server": in the server's configuration, "": none
    var spare: Bool? // the server's configuration has one too
    nonisolated struct Certificate: Decodable { var until: Int; var error: String } // until: 0 for none
    var https: Certificate? // nil where the server gets none
}

struct AddressView: View {
    let api: API
    @Binding var address: PublicAddress?
    @State private var token = ""
    @State private var removing = false
    @State private var busy = false
    @State private var retried = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let address {
                if address.possible { Section {
                    Toggle("Tự cập nhật \(address.domain) khi IP đổi", isOn: Binding(get: { address.on }, set: { turn($0) })).disabled(busy)
                    if busy { ProgressView("Đang kiểm tra") }
                    if address.on {
                        LabeledContent("IP public hiện tại", value: address.ip.isEmpty ? tr("Chưa kiểm tra") : address.ip)
                        LabeledContent("Kiểm tra gần nhất", value: when(address.checkedAt) ?? tr("Chưa kiểm tra"))
                        LabeledContent("Đổi IP gần nhất", value: when(address.changedAt) ?? tr("Chưa đổi lần nào"))
                        if !address.error.isEmpty { Label(address.error, systemImage: "exclamationmark.triangle") }
                    }
                } }
                if let https = address.https { Section {
                    LabeledContent("Chứng chỉ HTTPS", value: https.until == 0 ? tr("Chưa có") : tr("Dùng tới \(Date(timeIntervalSince1970: TimeInterval(https.until)).formatted(date: .abbreviated, time: .omitted)), tự gia hạn"))
                    if !https.error.isEmpty {
                        Label(https.error, systemImage: "exclamationmark.triangle")
                        Button("Thử lấy lại chứng chỉ") { run { try await api.perform("POST", "/api/address/https"); retried = true } }.disabled(busy)
                        if retried { Text("Đang thử lại. Mở lại mục này sau một phút để xem kết quả.").foregroundStyle(Color.muted) }
                    }
                } }
                Section {
                    if address.possible { DisclosureGroup("Đổi token Cloudflare") { VStack(alignment: .leading, spacing: 14) { form } } } else { form }
                    if address.token == "app" { Button("Gỡ token đã lưu", role: .destructive) { removing = true }.disabled(busy).removes() }
                } footer: { Text("Máy chủ kiểm tra mỗi 5 phút. Khi router nhận IP mới, bản ghi A của tên miền trên Cloudflare được đổi theo. Các bản ghi khác không bị đụng tới.") }
            }
        }
        .navigationTitle("Tên miền").navigationBarTitleDisplayMode(.inline).tip("domain")
        .task { await load() } // opening it again shows how a retry went
        .refreshable { await load() }
        .confirmationDialog(Text(address?.spare == true ? "Gỡ token đã lưu ở đây?" : "Gỡ token?"), isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ token đã lưu", role: .destructive) { run { try await api.perform("DELETE", "/api/address") } }
        } message: { Text(address?.spare == true ? "Máy chủ dùng lại token trong cấu hình của nó." : "Tên miền không còn tự đổi theo IP public.") }
        .errorAlert($error)
    }

    private func when(_ at: Int) -> String? {
        at == 0 ? nil : Date(timeIntervalSince1970: TimeInterval(at)).formatted(.relative(presentation: .named))
    }

    private func load() async {
        do { address = try await api.get("/api/address") } catch where !error.isCancellation { self.error = error } catch {}
    }

    @ViewBuilder
    private var form: some View {
        Text("App cần một token của Cloudflare, nơi quản lý tên miền.")
        Link("Mở trang tạo token", destination: Self.page).buttonStyle(.borderless)
        Steps(list: [tr("Trang đã điền sẵn hai quyền Zone:Read và DNS:Edit. Nên giới hạn ở đúng tên miền của bạn."), tr("Bấm Continue to summary, rồi Create Token, và sao chép token.")]).font(.subheadline)
        SecureField("Token Cloudflare", text: $token).frame(minHeight: 34)
        GoButton(title: "Thử và bật", busy: busy) {
            run {
                try await api.perform("PUT", "/api/address", Change(on: true, token: token.trimmingCharacters(in: .whitespacesAndNewlines)))
                token = ""
            }
        }
        .disabled(busy || token.isEmpty)
    }

    private struct Change: Encodable { var on: Bool; var token = "" }

    /// Cloudflare's page for a new token, with the two rights filled in.
    private static let page = URL(string: "https://dash.cloudflare.com/profile/api-tokens")!.appending(queryItems: [
        .init(name: "permissionGroupKeys", value: #"[{"key":"zone","type":"read"},{"key":"dns","type":"edit"}]"#), .init(name: "accountId", value: "*"), .init(name: "zoneId", value: "all"), .init(name: "name", value: "Buddy Vision")])

    private func turn(_ on: Bool) { run { try await api.perform("PUT", "/api/address", Change(on: on)) } }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        hideKeyboard()
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}
