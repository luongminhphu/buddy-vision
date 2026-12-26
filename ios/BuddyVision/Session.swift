import AuthenticationServices
import AuthenticationServices
import CryptoKit
import Foundation
import Observation

/// Who is signed in, and where.
@Observable
final class Session {
    private(set) var api: API?
    private(set) var user: User?
    var role: Role { user?.role ?? .viewer }
    var isDemo: Bool { api?.demo != nil }

    private static let serverKey = "server"

    init() {
        if ProcessInfo.processInfo.arguments.contains("-demo") {
            startDemo()
        } else if let server = Self.savedServer, let token = Keychain.read() {
            connect(API(base: server, token: token))
        }
    }

    static var savedServer: URL? { UserDefaults.standard.url(forKey: serverKey) }

    static func serverURL(_ text: String) -> URL? {
        var text = text.trimmingCharacters(in: .whitespaces)
        if !text.contains("://") { text = "https://" + text }
        guard let url = URL(string: text), url.scheme == "https", url.host() != nil else { return nil }
        return url
    }

    func startDemo() {
        let demo = DemoHome()
        connect(API(base: URL(string: "https://demo.invalid")!, demo: demo))
        user = demo.user
    }

    func signIn(server: URL, provider: Provider, browser: WebAuthenticationSession) async throws {
        let verifier = Data((0 ..< 32).map { _ in UInt8.random(in: .min ... .max) }).base64URL
        let challenge = Data(SHA256.hash(data: Data(verifier.utf8))).base64URL
        let start = server.appending(path: "auth/\(provider.id)/start").appending(queryItems: [.init(name: "challenge", value: challenge)])
        let back = try await browser.authenticate(using: start, callbackURLScheme: "buddyvision", preferredBrowserSession: nil)
        guard let code = URLComponents(url: back, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "code" })?.value else {
            throw APIError(code: "sign_in", message: "Đăng nhập không thành công. Hãy thử lại.")
        }
        let api = API(base: server)
        let reply: SessionReply = try await api.send("POST", "/api/session", ["code": code, "verifier": verifier])
        api.token = reply.token
        try Keychain.save(reply.token ?? "")
        UserDefaults.standard.set(server, forKey: Self.serverKey)
        connect(api)
        user = reply.user
    }

    /// A role can change while the app is closed.
    func refresh() async {
        guard let api, !isDemo, let reply: SessionReply = try? await api.get("/api/session") else { return }
        user = reply.user
    }

    func signOut() async {
        try? await api?.perform("DELETE", "/api/session")
        forget()
    }

    private func connect(_ api: API) {
        api.onSignedOut = { [weak self] in self?.forget() }
        self.api = api
    }

    private func forget() {
        if !isDemo { Keychain.delete() }
        api = nil
        user = nil
    }
}

private extension Data {
    var base64URL: String {
        base64EncodedString().replacing("+", with: "-").replacing("/", with: "_").replacing("=", with: "")
    }
}

enum Keychain {
    private static var query: [CFString: Any] {
        [kSecClass: kSecClassGenericPassword, kSecAttrService: "buddy-vision", kSecAttrAccount: "session"]
    }

    static func read() -> String? {
        var item: CFTypeRef?
        guard SecItemCopyMatching(query.merging([kSecReturnData: true]) { $1 } as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    static func save(_ token: String) throws {
        delete()
        let item = query.merging([kSecValueData: Data(token.utf8), kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]) { $1 }
        guard SecItemAdd(item as CFDictionary, nil) == errSecSuccess else {
            throw APIError(code: "keychain", message: "Không lưu được phiên đăng nhập trên thiết bị này.")
        }
    }

    static func delete() { SecItemDelete(query as CFDictionary) }
}
