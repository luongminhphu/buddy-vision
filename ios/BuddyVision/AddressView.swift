import SwiftUI

/// The home's own domain and the public address the server keeps it pointed at.
nonisolated struct PublicAddress: Decodable {
    var possible: Bool // the server was set up for it
    var on: Bool
    var domain, ip, error: String
    var checkedAt, changedAt: Int // 0 for never
}

struct AddressView: View {
    let api: API
    @Binding var address: PublicAddress?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let address {
                Section {
                    Toggle("Tự cập nhật \(address.domain) khi IP đổi", isOn: Binding(get: { address.on }, set: { turn($0) })).disabled(busy)
                    if busy { ProgressView("Đang kiểm tra") }
                    if address.on {
                        LabeledContent("IP public hiện tại", value: address.ip.isEmpty ? tr("Chưa kiểm tra") : address.ip)
                        LabeledContent("Kiểm tra gần nhất", value: when(address.checkedAt) ?? tr("Chưa kiểm tra"))
                        LabeledContent("Đổi IP gần nhất", value: when(address.changedAt) ?? tr("Chưa đổi lần nào"))
                        if !address.error.isEmpty { Label(address.error, systemImage: "exclamationmark.triangle") }
                    }
                } footer: {
                    Text("Máy chủ kiểm tra mỗi 5 phút. Khi router nhận IP mới, bản ghi A của tên miền trên Cloudflare được đổi theo. Các bản ghi khác không bị đụng tới.")
                }
            }
        }
        .navigationTitle("Tên miền và IP public").navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .errorAlert($error)
    }

    private func when(_ at: Int) -> String? {
        at == 0 ? nil : Date(timeIntervalSince1970: TimeInterval(at)).formatted(.relative(presentation: .named))
    }

    private func load() async {
        do { address = try await api.get("/api/address") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func turn(_ on: Bool) {
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform("PUT", "/api/address", ["on": on]) } catch { self.error = error }
            await load()
        }
    }
}
