import LocalAuthentication
import SwiftUI

/// Asks for Face ID, Touch ID or the passcode each time the app comes back. Signing in to the server stays as it is.
@Observable
final class AppLock {
    private(set) var isOn = UserDefaults.standard.bool(forKey: "lock")
    private(set) var isLocked = false
    private var asked = false // one question per lock, so that Cancel does not ask again by itself
    @ObservationIgnored private var cover: UIWindow? // a window of its own also hides open sheets

    /// "Face ID", "Touch ID", or "mật mã" on a phone without either.
    var method: String {
        let context = LAContext()
        _ = context.canEvaluatePolicy(.deviceOwnerAuthentication, error: nil)
        return switch context.biometryType {
        case .faceID: "Face ID"
        case .touchID: "Touch ID"
        default: tr("mật mã")
        }
    }

    func set(_ on: Bool) async throws {
        try await prove(on ? tr("Bật khoá Buddy Vision.") : tr("Tắt khoá Buddy Vision."))
        isOn = on
        UserDefaults.standard.set(on, forKey: "lock")
    }

    func follow(_ phase: ScenePhase, session: Session, starting: Bool) {
        guard isOn, session.api != nil else { return hide() }
        if starting || phase == .background { (isLocked, asked) = (true, false) }
        if phase != .active { return show(session) } // the app switcher shows no camera either
        guard isLocked else { return hide() }
        show(session)
        if !asked { Task { await unlock() } }
    }

    func unlock() async {
        asked = true
        guard (try? await prove(tr("Mở Buddy Vision để xem camera."))) != nil else { return }
        open()
    }

    func open() {
        isLocked = false
        hide()
    }

    private func prove(_ reason: String) async throws {
        do { _ = try await LAContext().evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) } catch let error as LAError where error.code == .passcodeNotSet {
            throw APIError(code: "lock", message: tr("iPhone này chưa đặt mật mã. Hãy đặt mật mã trong Cài đặt của iPhone trước."))
        }
    }

    private func show(_ session: Session) {
        guard cover == nil, let scene = UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).first else { return }
        let window = UIWindow(windowScene: scene)
        window.windowLevel = .alert + 1
        window.rootViewController = UIHostingController(rootView: LockView(lock: self, session: session).tint(session.accent))
        window.isHidden = false
        cover = window
    }

    private func hide() {
        cover?.isHidden = true
        cover = nil
    }
}

struct LockView: View {
    let lock: AppLock
    let session: Session
    @State private var goingOut = false

    var body: some View {
        VStack(spacing: 20) {
            LogoView(own: session.layout.logo, size: 88)
            Text("Buddy Vision").font(.title2.bold())
            if lock.isLocked {
                Button("Mở khoá bằng \(lock.method)") { Task { await lock.unlock() } }.prominent().controlSize(.large)
                Button("Đăng xuất") { goingOut = true }.frame(minHeight: 44)
                    .confirmationDialog("Đăng xuất khỏi iPhone này?", isPresented: $goingOut, titleVisibility: .visible) {
                        Button("Đăng xuất khỏi iPhone này", role: .destructive) { Task { await session.signOut(); lock.open() } }
                    } message: { Text("Lần tới bạn phải đăng nhập lại.") }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background { SoftDiamonds() }
        .background(Color.page)
        .ignoresSafeArea()
        .accessibilityAddTraits(.isModal)
    }
}
