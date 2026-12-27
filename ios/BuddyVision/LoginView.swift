import AuthenticationServices
import SwiftUI

struct LoginView: View {
    @Environment(Session.self) private var session
    @Environment(\.webAuthenticationSession) private var browser
    @State private var address = Session.savedServer?.absoluteString ?? ""
    @State private var server: URL?
    @State private var providers: [Provider] = []
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            Form {
                HStack(spacing: 14) {
                    LogoView(size: 68)
                    Text("Mọi camera trong nhà, trên một bản đồ.").font(.headline)
                }
                Section {
                    TextField("camera.nhacuaban.vn", text: $address)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .submitLabel(.continue)
                        .onSubmit(findServer)
                        .onChange(of: address) { providers = [] }
                    if providers.isEmpty {
                        Button(action: findServer) { Text("Tiếp tục").frame(maxWidth: .infinity) }.prominent().controlSize(.large).disabled(address.isEmpty || busy)
                    }
                } header: {
                    Text("Địa chỉ máy chủ")
                } footer: {
                    Text("Hỏi người đã cài Buddy Vision trong nhà bạn để lấy địa chỉ này.")
                }
                if !providers.isEmpty {
                    Section {
                        ForEach(providers) { provider in
                            Button { signIn(provider) } label: { Text("Đăng nhập bằng \(provider.name)").frame(maxWidth: .infinity) }.prominent().controlSize(.large).disabled(busy)
                        }
                    } footer: {
                        Text(providers.contains { $0.id == "passkey" } ? "Passkey không cần thêm mã. Các cách khác cần mã từ ứng dụng xác thực." : "Bạn sẽ cần thêm mã từ ứng dụng xác thực.")
                    }
                }
                Section { LanguageRow() }
                Section {
                    Button("Xem nhà mẫu") { session.startDemo() }
                } footer: {
                    Text("Thử mọi tính năng với dữ liệu mẫu, không cần máy chủ.")
                }
            }
            .scrollContentBackground(.hidden)
            .background { SoftDiamonds().ignoresSafeArea() }
            .background(Color.page)
            .navigationTitle("Buddy Vision")
            .overlay { if busy { ProgressView() } }
            .errorAlert($error)
            .onAppear { (error, session.notice) = (session.notice, nil) }
        }
    }

    private func findServer() {
        guard let url = Session.serverURL(address) else {
            error = APIError(code: "address", message: tr("Hãy nhập địa chỉ bắt đầu bằng https://, ví dụ camera.nhacuaban.vn."))
            return
        }
        run {
            let info: ServerInfo = try await API(base: url).get("/api/info")
            server = url
            providers = info.providers
        }
    }

    private func signIn(_ provider: Provider) {
        guard let server else { return }
        run { try await session.signIn(server: server, provider: provider, browser: browser) }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin {
                // Closing the sign-in page is a choice, not a failure.
            } catch { self.error = error }
        }
    }
}
