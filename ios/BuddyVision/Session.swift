import AuthenticationServices
import CryptoKit
import SwiftUI
import Observation
import UserNotifications

/// Who is signed in, and where.
@Observable
final class Session {
    private(set) var api: API?
    private(set) var user: User?
    var role: Role { user?.role ?? .viewer }
    var isDemo: Bool { api?.demo != nil }
    private(set) var layout = UserDefaults.standard.data(forKey: "layout").flatMap { try? JSONDecoder().decode(Layout.self, from: $0) } ?? Layout() {
        didSet { UserDefaults.standard.set(try? JSONEncoder().encode(layout), forKey: "layout") }
    }
    /// Whether the server can send alerts to this phone; nil until it was asked.
    private(set) var pushReady: Bool?
    var accent: Color { Accent(rawValue: layout.accent)?.color ?? Accent.green.color }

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
        guard let api else { return }
        if let saved: Layout = try? await api.get("/api/layout") { layout = saved }
        if !isDemo, let reply: SessionReply = try? await api.get("/api/session") { user = reply.user }
        if !isDemo, await UNUserNotificationCenter.current().notificationSettings().authorizationStatus == .authorized {
            UIApplication.shared.registerForRemoteNotifications()
        }
    }

    func register(_ token: Data) async {
        struct Phone: Encodable { var token: String; var sandbox: Bool }
        #if DEBUG
        let sandbox = true
        #else
        let sandbox = false
        #endif
        guard let api, !isDemo else { return }
        let phone = Phone(token: token.map { String(format: "%02x", $0) }.joined(), sandbox: sandbox)
        let reply: [String: Bool]? = try? await api.send("POST", "/api/devices", phone) // tried again at the next launch
        pushReady = reply?["push"]
    }

    /// Shows the change at once and takes it back if the server did not keep it.
    func arrange(_ change: (inout Layout) -> Void) async throws {
        let before = layout
        change(&layout)
        guard let api, layout != before else { return }
        do { try await api.perform("PUT", "/api/layout", layout) } catch {
            layout = before
            throw error
        }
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

/// Accent colours that keep text readable in both themes.
enum Accent: String, CaseIterable, Identifiable {
    case green, blue, purple, pink, graphite

    var id: Self { self }
    var label: String {
        switch self {
        case .green: "Xanh lục"
        case .blue: "Xanh dương"
        case .purple: "Tím"
        case .pink: "Hồng"
        case .graphite: "Than chì"
        }
    }
    var color: Color {
        let (light, dark) = switch self {
        case .green: (0x0E6B61, 0x4FC2B0)
        case .blue: (0x1D5FA8, 0x7DB7F0)
        case .purple: (0x6B4BB0, 0xB9A2F0)
        case .pink: (0xA83268, 0xF09CC0)
        case .graphite: (0x3F4E57, 0xB4C2CA)
        }
        return Color(light: light, dark: dark)
    }
}

extension Color {
    nonisolated init(light: Int, dark: Int) {
        self.init(uiColor: UIColor { traits in
            let hex = traits.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat(hex >> 16 & 255) / 255, green: CGFloat(hex >> 8 & 255) / 255, blue: CGFloat(hex & 255) / 255, alpha: 1)
        })
    }

    /// Supporting text. The system's secondary colour stays under 4.5:1 on white.
    static let muted = Color(light: 0x565E66, dark: 0xAEB6BD)
    /// Something is happening now.
    static let alert = Color(light: 0xF08A24, dark: 0xFFB347)
    /// Text on an accent or alert fill.
    static let onAccent = Color(light: 0xFFFFFF, dark: 0x0B1513)
}

extension View {
    func prominent() -> some View { buttonStyle(.borderedProminent).foregroundStyle(Color.onAccent) }
}
