import Foundation

nonisolated struct APIError: LocalizedError, Decodable {
    var code: String
    var message: String
    var errorDescription: String? { message }
}

/// A text of the app in the language it runs in. SwiftUI does this by itself for texts written straight into a view.
nonisolated func tr(_ text: String.LocalizationValue) -> String { String(localized: text) }

/// "vi" or "en". iOS picks it, and lets the person change it for this app in Settings.
nonisolated let appLanguage = Bundle.main.preferredLocalizations.first ?? "vi"

/// Talks to the person's own server, or to the built-in demo home.
final class API {
    let base: URL
    var token: String?
    let demo: DemoHome?
    var onSignedOut: () -> Void = {}
    var askConsent: (String) async -> Bool = { _ in false }

    init(base: URL, token: String? = nil, demo: DemoHome? = nil) {
        self.base = base
        self.token = token
        self.demo = demo
    }

    func get<T: Decodable>(_ path: String, heard: (HTTPURLResponse) -> Void = { _ in }) async throws -> T {
        try Self.decode(await data("GET", path, heard: heard))
    }

    func send<T: Decodable>(_ method: String, _ path: String, _ body: some Encodable) async throws -> T {
        try Self.decode(await data(method, path, JSONEncoder().encode(body)))
    }

    func perform(_ method: String, _ path: String, _ body: some Encodable = [String: String]()) async throws {
        _ = try await data(method, path, JSONEncoder().encode(body))
    }

    /// Turns the camera or its lens. No values stop it.
    func move(_ camera: Camera, pan: Double = 0, tilt: Double = 0, zoom: Double = 0) async throws {
        try await perform("POST", "/api/cameras/\(camera.id)/move", ["pan": pan, "tilt": tilt, "zoom": zoom])
    }

    func data(_ method: String, _ path: String, _ body: Data? = nil, heard: (HTTPURLResponse) -> Void = { _ in }) async throws -> Data {
        do { return try await answer(method, path, body, heard) } catch let error as APIError where error.code == "ai_consent" {
            guard await askConsent(error.message) else {
                throw APIError(code: "declined", message: tr("Bạn chưa cho phép gửi hình tới dịch vụ AI, nên việc này chưa làm được."))
            }
            try await perform("PUT", "/api/ai-consent", ["allowed": true])
            return try await answer(method, path, body, heard)
        }
    }

    private func answer(_ method: String, _ path: String, _ body: Data?, _ heard: (HTTPURLResponse) -> Void) async throws -> Data {
        if let demo { return try demo.answer(method, path, body) }
        guard let url = URL(string: path, relativeTo: base) else { throw URLError(.badURL) }
        var request = URLRequest(url: url, timeoutInterval: Self.patience(method, path))
        request.httpMethod = method
        request.httpBody = body
        request.setValue(path == "/api/scans" ? "model/gltf-binary" : path.contains("/faces") ? "image/jpeg" : path.contains("/firmware?") ? "application/octet-stream" : path == "/api/backups/restore" ? "multipart/form-data; boundary=\(Self.boundary)" : "application/json", forHTTPHeaderField: "Content-Type")
        request.httpShouldHandleCookies = false // or the next line would be ignored
        request.setValue("bv_lang=\(appLanguage)", forHTTPHeaderField: "Cookie") // what the server writes comes in the same language
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        let (data, response): (Data, URLResponse)
        do {
            (data, response) = try await URLSession.shared.data(for: request)
        } catch let error as URLError where error.code != .cancelled {
            throw APIError(code: "offline", message: tr("Không kết nối được tới máy chủ. Hãy kiểm tra mạng và địa chỉ máy chủ."))
        }
        guard let http = response as? HTTPURLResponse, (200 ..< 300).contains(http.statusCode) else {
            let error = (try? JSONDecoder().decode(APIError.self, from: data))
                ?? APIError(code: "server", message: tr("Địa chỉ này không trả lời như một máy chủ Buddy Vision."))
            if error.code == "signed_out" { onSignedOut() }
            throw error
        }
        heard(http)
        return data
    }

    /// Only large files, everything the server keeps, and other companies' services may take longer.
    private static func patience(_ method: String, _ path: String) -> TimeInterval {
        if path.hasPrefix("/api/backups") || path == "/api/update" { return 1800 }
        if path.hasPrefix("/api/scans") || path.contains("/firmware?") { return 300 }
        if method == "POST", ["/api/cameras", "/api/cameras/label"].contains(path) { return 130 } // a camera starts anew after its first password
        return ["/api/ask", "/api/discover", "/api/gadgets/found", "/api/ai", "/api/mail", "/api/address"].contains(path) || path.hasPrefix("/api/channels") || path.hasPrefix("/api/xiaomi") || path.contains("/gateway/") || path.contains("/matter") || path.hasSuffix("/refresh") ? 130 : 35
    }

    private static let boundary = UUID().uuidString

    /// A form as browsers send it. The file comes last, as the server wants it.
    static func form(_ fields: [String: String], file: Data) -> Data {
        var body = Data()
        for (name, value) in fields { body += Data("--\(boundary)\r\nContent-Disposition: form-data; name=\"\(name)\"\r\n\r\n\(value)\r\n".utf8) }
        body += Data("--\(boundary)\r\nContent-Disposition: form-data; name=\"file\"; filename=\"backup\"\r\n\r\n".utf8)
        return body + file + Data("\r\n--\(boundary)--\r\n".utf8)
    }

    private static func decode<T: Decodable>(_ data: Data) throws -> T {
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw APIError(code: "server", message: tr("Máy chủ trả về dữ liệu lạ. Hãy cập nhật ứng dụng hoặc máy chủ."))
        }
    }
}

extension Error {
    /// A task that was cancelled because its screen went away is not something to show.
    var isCancellation: Bool {
        self is CancellationError || (self as? URLError)?.code == .cancelled
    }
}
