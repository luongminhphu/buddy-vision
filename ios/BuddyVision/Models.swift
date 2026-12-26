import Foundation

nonisolated enum Role: String, Codable, CaseIterable, Identifiable {
    case viewer, operate = "operator", admin

    var id: Self { self }
    var label: String {
        switch self {
        case .viewer: "Người xem"
        case .operate: "Người vận hành"
        case .admin: "Quản trị viên"
        }
    }
    var detail: String {
        switch self {
        case .viewer: "Xem camera, sự kiện và nhận việc khi có cảnh báo"
        case .operate: "Xem, quay camera và chỉnh hình ảnh"
        case .admin: "Toàn quyền, gồm camera và người dùng"
        }
    }
}

nonisolated struct User: Codable, Identifiable {
    var id: Int
    var provider: String
    var principal: String
    var role: Role
    var name: String
    var protected: Bool
}

nonisolated struct Provider: Codable, Identifiable {
    var id: String
    var name: String
}

nonisolated struct ServerInfo: Codable { var providers: [Provider] }
nonisolated struct SessionReply: Codable { var token: String?; var user: User }

nonisolated struct Camera: Codable, Identifiable, Hashable {
    var id: String
    var name: String
    var url: String
    var username: String
    var offline: Bool?
    var events: String? // "failed" or "none" when the camera reports nothing
}

nonisolated struct CameraDetail: Codable {
    nonisolated struct Info: Codable { var manufacturer, model, firmware, serial: String }
    nonisolated struct Profile: Codable, Hashable, Identifiable {
        var token: String
        var name: String
        var width: Int
        var height: Int
        var id: String { token }
    }
    var info: Info
    var profiles: [Profile]
    var ptz: Bool
}

nonisolated struct Choice: Codable, Hashable, Identifiable {
    var value: String
    var label: String
    var id: String { value }
}

nonisolated struct CameraOption: Codable, Identifiable {
    var id: String
    var group: String
    var label: String
    var kind: String
    var value: String
    var min: Double
    var max: Double
    var step: Double
    var choices: [Choice]?
    var confirm: Bool
}

nonisolated struct Found: Codable, Identifiable {
    var url: String
    var name: String
    var model: String
    var brand: String
    var added: Bool

    var id: String { url }
    var host: String { URL(string: url)?.host() ?? url }
    var title: String { name.isEmpty ? (model.isEmpty ? "Camera \(host)" : model) : name }
}

nonisolated struct Brand: Codable, Identifiable {
    var id: String
    var name: String
    var account: String
    var steps: [String]
    var extras: String
}

nonisolated struct CameraEvent: Codable, Identifiable {
    var id: Int
    var cameraId: String
    var cameraName: String
    var kind: String
    var at: Int
    var picture: Bool?

    static let kinds = ["person", "vehicle", "pet", "face", "line", "intrusion", "tamper", "motion"]
    var date: Date { Date(timeIntervalSince1970: TimeInterval(at)) }
    var label: String { Self.label(kind) }
    var symbol: String { Self.symbol(kind) }
    static func label(_ kind: String) -> String {
        switch kind {
        case "person": "Có người"
        case "vehicle": "Có xe"
        case "pet": "Có thú cưng"
        case "face": "Có khuôn mặt"
        case "line": "Vượt hàng rào ảo"
        case "intrusion": "Xâm nhập vùng"
        case "tamper": "Camera bị che hoặc xoay"
        default: "Có chuyển động"
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "person": "figure.walk"
        case "vehicle": "car.fill"
        case "pet": "pawprint.fill"
        case "face": "face.smiling"
        case "line": "line.diagonal"
        case "intrusion": "square.dashed"
        case "tamper": "exclamationmark.triangle.fill"
        default: "waveform"
        }
    }
}

nonisolated struct Question: Codable, Identifiable {
    var id = 0
    var text: String
    var cameraId: String
    var everyMinutes: Int
    var answer = ""
    var state = ""
    var answeredAt = 0
}

nonisolated struct Questions: Codable { var enabled: Bool; var questions: [Question] }
nonisolated struct Answer: Codable { var answer: String; var state: String }

/// Something the house keeps an eye on.
nonisolated struct Watch: Codable, Identifiable, Equatable {
    var id = 0
    var kind = "door"
    var name = ""
    var cameraId: String
    var minutes = 15
    var from = "" // "22:00"; empty means all day
    var to = ""
    var enabled = true

    static let kinds = ["door", "shutter", "light", "delivery", "person"]
    static func label(_ kind: String) -> String {
        switch kind {
        case "door": "Cửa, cổng"
        case "shutter": "Cửa cuốn"
        case "light": "Đèn"
        case "delivery": "Giao hàng"
        default: "Có người"
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "door": "door.left.hand.open"
        case "shutter": "door.garage.open"
        case "light": "lightbulb.fill"
        case "delivery": "shippingbox.fill"
        default: "figure.stand"
        }
    }

    /// Doors, shutters and lights are looked at again and again; the rest wait for the camera to see something.
    var looks: Bool { ["door", "shutter", "light"].contains(kind) }
    var summary: String {
        let hours = from.isEmpty ? "cả ngày" : "từ \(from) đến \(to)"
        switch kind {
        case "delivery": return "Báo khi có thể có người giao hàng, \(hours)"
        case "person": return "Báo khi camera thấy người, \(hours)"
        default: return "Nhắc khi \(kind == "light" ? "bật" : "mở")\(minutes > 0 ? " quá \(minutes) phút" : ""), \(hours)"
        }
    }
}

nonisolated struct HouseAlert: Codable, Identifiable {
    var id: Int
    var text: String
    var kind: String
    var cameraId: String
    var cameraName: String
    var at: Int
    var takenBy: String
    var endedAt: Int
    var mine: Bool?

    var date: Date { Date(timeIntervalSince1970: TimeInterval(at)) }
}

/// The scanned home, in metres with Y up, as RoomPlan reports it.
extension Camera {
    /// What keeps a camera from watching, if anything.
    var trouble: (label: String, symbol: String)? {
        if offline == true { return ("Mất kết nối", "video.slash") }
        return events == "failed" ? ("Không báo sự kiện", "bell.slash") : nil
    }
}

nonisolated struct HouseMap: Codable, Equatable {
    nonisolated struct Surface: Codable, Equatable {
        var kind: String
        var size: [Float]
        var transform: [Float]
    }
    nonisolated struct Pin: Codable, Equatable, Identifiable {
        var cameraId: String
        var x: Float = 0
        var y: Float = 2.2
        var z: Float = 0
        var heading: Float = 0
        var view: Float = 90
        var range: Float = 5
        var id: String { cameraId }
    }
    var surfaces: [Surface] = []
    var pins: [Pin] = []
}

/// How one person arranged the app. The server keeps it, so the browser version matches.
nonisolated struct Layout: Codable, Equatable {
    var home = ["map", "assistant", "cameras", "events"]
    var tabs = ["home", "cameras", "events"]
    var hidden: [String] = [] // "home:events" is a section, "tab:events" a screen
    var cameras: [String] = []
    var tile = "large"
    var theme = "system"
    var accent = "blue"
    var logo: Data? // a small PNG shown in place of the app's own

    var shownHome: [String] { home.filter { !hidden.contains("home:\($0)") } }
    var shownTabs: [String] { tabs.filter { !hidden.contains("tab:\($0)") } }

    /// Cameras added since the last arrangement come last.
    func sorted(_ list: [Camera]) -> [Camera] {
        let place = Dictionary(cameras.enumerated().map { ($1, $0) }, uniquingKeysWith: { first, _ in first })
        return list.enumerated().sorted { (place[$0.element.id] ?? .max, $0.offset) < (place[$1.element.id] ?? .max, $1.offset) }.map(\.element)
    }
}
