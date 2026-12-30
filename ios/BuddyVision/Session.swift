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
    private(set) var neverAsked = false // whether this iPhone may show notifications
    var pushFailed = false
    /// The person turned alerts off here. iOS keeps its own permission.
    private(set) var alertsOff = UserDefaults.standard.bool(forKey: "alertsOff") { didSet { UserDefaults.standard.set(alertsOff, forKey: "alertsOff") } }
    /// The camera of a notification that was tapped, until it is open.
    var wanted: Wanted?
    var accent: Color { Accent(rawValue: layout.accent)?.color ?? Accent.blue.color }

    private(set) var scans = ScanModels()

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
        let start = server.appending(path: "auth/\(provider.id)/start").appending(queryItems: [.init(name: "challenge", value: challenge), .init(name: "lang", value: appLanguage)])
        let back = try await browser.authenticate(using: start, callbackURLScheme: "buddyvision", preferredBrowserSession: nil)
        guard let code = URLComponents(url: back, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "code" })?.value else {
            throw APIError(code: "sign_in", message: tr("Đăng nhập không thành công. Hãy thử lại."))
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
        if !isDemo, let reply: SessionReply = try? await api.get("/api/session") { (user, ai, pushReady) = (reply.user, reply.ai ?? "", reply.push) }
        // Notifications and emails follow the language of the app.
        if !isDemo, let user, UserDefaults.standard.string(forKey: "toldLanguage") != "\(user.id) \(appLanguage)",
           (try? await api.perform("POST", "/api/language", ["language": appLanguage])) != nil {
            UserDefaults.standard.set("\(user.id) \(appLanguage)", forKey: "toldLanguage")
        }
        if isDemo, let demo = api.demo { (user, ai) = (demo.user, "Anthropic") }
        let permission = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
        neverAsked = permission == .notDetermined
        if !isDemo, !alertsOff, permission == .authorized {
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
        guard let api, !isDemo, !alertsOff else { return }
        pushFailed = false
        let phone = Phone(token: token.map { String(format: "%02x", $0) }.joined(), sandbox: sandbox)
        let reply: [String: Bool]? = try? await api.send("POST", "/api/devices", phone) // tried again at the next launch
        pushReady = reply?["push"]
    }

    func setAlerts(_ on: Bool) async throws {
        if !isDemo {
            if on {
                alertsOff = false // before the token arrives
                UIApplication.shared.registerForRemoteNotifications()
            } else {
                try await api?.perform("DELETE", "/api/browsers") // forgets every device of this sign-in, which is this phone
                UIApplication.shared.unregisterForRemoteNotifications()
            }
        }
        alertsOff = !on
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

    /// The server starts anew with the data of a backup, which knows nothing of this sign-in.
    func restored() {
        forget()
        notice = Restored()
    }

    private func connect(_ api: API) {
        api.onSignedOut = { [weak self, weak api] in
            guard let self, self.api === api else { return } // a late answer to an earlier session
            forget()
            notice = APIError(code: "signed_out", message: tr("Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại."))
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
            let alert = UIAlertController(title: tr("Cho phép gửi hình tới dịch vụ AI?"), message: text, preferredStyle: .alert)
            alert.addAction(UIAlertAction(title: tr("Không"), style: .cancel) { _ in answer.resume(returning: false) })
            alert.addAction(UIAlertAction(title: tr("Đồng ý"), style: .default) { _ in answer.resume(returning: true) })
            top.present(alert, animated: true)
        }
    }

    /// Closes sheets, so that something else can be shown.
    static func closeEverything() async {
        guard let root = UIApplication.shared.connectedScenes.compactMap({ ($0 as? UIWindowScene)?.windows.first { $0.windowLevel == .normal } }).first?.rootViewController,
              root.presentedViewController != nil else { return }
        await withCheckedContinuation { done in root.dismiss(animated: false) { done.resume() } }
        try? await Task.sleep(for: .milliseconds(100)) // SwiftUI learns of it a moment later
    }

    private func forget() {
        if !isDemo {
            Keychain.delete()
            UIApplication.shared.unregisterForRemoteNotifications() // the server may not have heard of it
        }
        Floating.shared.stop() // it would go on above other apps
        api = nil
        user = nil
        wanted = nil
        scans = ScanModels()
        ScanModels.forget()
        Snapshot.last = [:] // the next person may not be allowed to see them
    }
}

/// Good news on the login page.
struct Restored: LocalizedError { var errorDescription: String? { tr("Máy chủ đang khởi động lại với dữ liệu trong bản sao lưu. Hãy chờ khoảng một phút rồi đăng nhập lại.") } }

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
            throw APIError(code: "keychain", message: tr("Không lưu được phiên đăng nhập trên thiết bị này."))
        }
    }

    static func delete() { SecItemDelete(query as CFDictionary) }
}

/// Accent colours that keep text readable in both themes.
enum Accent: String, CaseIterable, Identifiable {
    case blue, green, clay, brown, graphite

    var id: Self { self }
    var label: String {
        switch self {
        case .green: tr("Xanh rêu")
        case .brown: tr("Nâu ấm")
        case .clay: tr("Đất nung")
        case .blue: tr("Xanh logo")
        case .graphite: tr("Than chì")
        }
    }
    var color: Color {
        let (light, dark) = switch self {
        case .green: (0x55652F, 0xBDCB98)
        case .brown: (0x7A5238, 0xDCB999)
        case .clay: (0x964530, 0xEEB09C)
        case .blue: (0x305390, 0xA9C1EC)
        case .graphite: (0x45494F, 0xC5C9CF)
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
    static let muted = Color(light: 0x5B6375, dark: 0xB0B7C5)
    /// Something is happening now.
    static let alert = Color(light: 0xE8B04A, dark: 0xECC077)
    static let alertText = Color(light: 0x855600, dark: 0xECC077) // that gold is too pale to read on white
    /// The soft page behind the cards, and the cards.
    static let page = Color(light: 0xFAF8F4, dark: 0x161A22)
    static let card = Color(light: 0xFFFFFF, dark: 0x1F2530)
    /// Text on an accent or alert fill.
    static let onAccent = Color(light: 0xFFFFFF, dark: 0x101A2C)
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
        Group {
            if let picture = own.flatMap({ UIImage(data: $0) }) {
                Image(uiImage: picture).resizable().scaledToFit()
                    .frame(width: size, height: size)
                    .background(.white, in: .rect(cornerRadius: size * 0.24))
                    .clipShape(.rect(cornerRadius: size * 0.24))
                    .overlay { RoundedRectangle(cornerRadius: size * 0.24).strokeBorder(Color(.separator).opacity(0.5)) }
            } else {
                Image(.logo).resizable().scaledToFit().frame(width: size, height: size) // has its round corners in the picture
            }
        }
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

/// The system's form and list on the app's own soft page and cards. The system's grey for headings and details is too faint here.
struct SoftForm<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        Form { Group { content }.listRowBackground(Color.card) }.disclosureGroupStyle(Folds()).scrollContentBackground(.hidden).background(Color.page).foregroundStyle(Color.primary, Color.muted)
    }
}

struct SoftList<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        List { Group { content }.listRowBackground(Color.card) }.disclosureGroupStyle(Folds()).scrollContentBackground(.hidden).background(Color.page).foregroundStyle(Color.primary, Color.muted)
    }
}

/// Opens in place, so its arrow points down; the arrow to the right belongs to rows that open a page.
private struct Folds: DisclosureGroupStyle {
    func makeBody(configuration: Configuration) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Button { withAnimation(UIAccessibility.isReduceMotionEnabled ? nil : .default) { configuration.isExpanded.toggle() } } label: {
                HStack {
                    configuration.label.multilineTextAlignment(.leading)
                    Spacer()
                    Image(systemName: "chevron.down").font(.caption.weight(.semibold)).foregroundStyle(Color.muted)
                        .rotationEffect(.degrees(configuration.isExpanded ? 180 : 0)).accessibilityHidden(true)
                }
                .frame(minHeight: 32).contentShape(Rectangle().inset(by: -6)) // 44 to press
            }
            .buttonStyle(.plain)
            .accessibilityValue(configuration.isExpanded ? "Đang mở" : "Đang gập")
            if configuration.isExpanded { configuration.content.frame(maxWidth: .infinity, alignment: .leading) }
        }
    }
}

extension View {
    /// A row that removes something. The colours of the form would hide its red.
    func removes() -> some View { foregroundStyle(Color(light: 0xB3261E, dark: 0xFF8A80)) }
    func prominent() -> some View { buttonStyle(.borderedProminent).modifier(OnAccent()).listRowSeparator(.hidden, edges: .bottom) }
}

/// White on the grey of a button that is off can't be read.
private struct OnAccent: ViewModifier {
    @Environment(\.isEnabled) private var on

    func body(content: Content) -> some View { content.foregroundStyle(on ? Color.onAccent : Color.muted) }
}
