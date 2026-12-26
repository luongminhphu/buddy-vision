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
    private(set) var ai = "" // who gets pictures for AI features; empty when the server has none
    var notice: Error? // why the login page came back
    var role: Role { user?.role ?? .viewer }
    var isDemo: Bool { api?.demo != nil }
    private(set) var layout = UserDefaults.standard.data(forKey: "layout").flatMap { try? JSONDecoder().decode(Layout.self, from: $0) } ?? Layout() {
        didSet { UserDefaults.standard.set(try? JSONEncoder().encode(layout), forKey: "layout") }
    }
    /// Whether the server can send alerts to this phone; nil until it was asked.
    private(set) var pushReady: Bool?
    var accent: Color { Accent(rawValue: layout.accent)?.color ?? Accent.brown.color }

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
        if !isDemo, let reply: SessionReply = try? await api.get("/api/session") { (user, ai) = (reply.user, reply.ai ?? "") }
        if isDemo, let demo = api.demo { (user, ai) = (demo.user, "Anthropic") }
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
        let old = api
        forget() // the phone is signed out at once, also when the server cannot be reached
        try? await old?.perform("DELETE", "/api/session")
    }

    func deleteAccount() async throws {
        try await api?.perform("DELETE", "/api/me")
        forget()
    }

    private func connect(_ api: API) {
        api.onSignedOut = { [weak self, weak api] in
            guard let self, self.api === api else { return } // a late answer to an earlier session
            forget()
            notice = APIError(code: "signed_out", message: "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại.")
        }
        api.askConsent = { await Self.agrees(to: $0) }
        self.api = api
    }

    /// Asks over whatever is on screen, sheets included.
    private static func agrees(to text: String) async -> Bool {
        var top = UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.first?.rootViewController
        while let next = top?.presentedViewController { top = next }
        guard let top else { return false }
        return await withCheckedContinuation { answer in
            let alert = UIAlertController(title: "Cho phép gửi hình tới dịch vụ AI?", message: text, preferredStyle: .alert)
            alert.addAction(UIAlertAction(title: "Không", style: .cancel) { _ in answer.resume(returning: false) })
            alert.addAction(UIAlertAction(title: "Đồng ý", style: .default) { _ in answer.resume(returning: true) })
            top.present(alert, animated: true)
        }
    }

    private func forget() {
        if !isDemo {
            Keychain.delete()
            UIApplication.shared.unregisterForRemoteNotifications() // the server may not have heard of it
        }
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
    case brown, clay, green, navy, graphite

    var id: Self { self }
    var label: String {
        switch self {
        case .green: "Xanh rêu"
        case .brown: "Nâu ấm"
        case .clay: "Đất nung"
        case .navy: "Xanh đậm"
        case .graphite: "Than chì"
        }
    }
    var color: Color {
        let (light, dark) = switch self {
        case .green: (0x55652F, 0xBDCB98)
        case .brown: (0x7A5238, 0xDCB999)
        case .clay: (0x964530, 0xEEB09C)
        case .navy: (0x40597A, 0xAFC3DC)
        case .graphite: (0x504A45, 0xCBC3BB)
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
    static let muted = Color(light: 0x6F6358, dark: 0xBCAFA2)
    /// Something is happening now.
    static let alert = Color(light: 0xE8B04A, dark: 0xECC077)
    /// The soft page behind the cards, and the cards.
    static let page = Color(light: 0xFAF7F2, dark: 0x1C1815)
    static let card = Color(light: 0xFFFDFA, dark: 0x26211D)
    /// Text on an accent or alert fill.
    static let onAccent = Color(light: 0xFFFFFF, dark: 0x2A1C12)
}

/// The rounded diamond of the app's mark, as wide as its frame.
nonisolated struct Diamond: InsettableShape {
    var inset: CGFloat = 0

    func inset(by amount: CGFloat) -> Diamond { Diamond(inset: inset + amount) }
    func path(in rect: CGRect) -> Path {
        // Rounded corners do not reach the tips, so the square is a little larger than a sharp one.
        let side = min(rect.width, rect.height) * 0.81 - inset * 2
        let square = CGRect(x: -side / 2, y: -side / 2, width: side, height: side)
        return Path(roundedRect: square, cornerRadius: side * 0.28)
            .applying(CGAffineTransform(translationX: rect.midX, y: rect.midY).rotated(by: .pi / 4))
    }
}

/// The person's own logo, or the app's.
struct LogoView: View {
    var own: Data?
    let size: CGFloat

    var body: some View {
        let picture = own.flatMap { UIImage(data: $0) }
        Image(uiImage: picture ?? UIImage(resource: .logo)).resizable().scaledToFit()
            .padding(picture == nil ? size * 0.14 : 0)
            .frame(width: size, height: size)
            .background(.white, in: .rect(cornerRadius: size * 0.24))
            .clipShape(.rect(cornerRadius: size * 0.24))
            .overlay { RoundedRectangle(cornerRadius: size * 0.24).strokeBorder(Color(.separator).opacity(0.5)) }
            .accessibilityHidden(true)
    }
}

/// Two large, faint diamonds behind the home and the sign-in page.
struct SoftDiamonds: View {
    var body: some View {
        GeometryReader { frame in
            let size = min(frame.size.width, frame.size.height)
            Diamond().fill(.tint.opacity(0.08)).frame(width: size * 1.1, height: size * 1.1).position(x: frame.size.width * 0.95, y: size * 0.12)
            Diamond().strokeBorder(Color.alert.opacity(0.14), lineWidth: size * 0.09).frame(width: size * 0.6, height: size * 0.6).position(x: size * 0.06, y: frame.size.height * 0.92)
        }
        .accessibilityHidden(true)
    }
}

/// The system's form and list on the app's own soft page and cards.
struct SoftForm<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        Form { Group { content }.listRowBackground(Color.card) }.scrollContentBackground(.hidden).background(Color.page)
    }
}

struct SoftList<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        List { Group { content }.listRowBackground(Color.card) }.scrollContentBackground(.hidden).background(Color.page)
    }
}

extension View {
    func prominent() -> some View { buttonStyle(.borderedProminent).foregroundStyle(Color.onAccent) }
}
