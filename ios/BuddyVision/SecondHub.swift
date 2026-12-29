import SwiftUI

/// The second hub: a machine that keeps a copy of everything and can lead instead. The page holds this, so that a change
/// of lead goes on while its card is off screen.
@Observable final class SecondHub {
    nonisolated struct News: Codable, Equatable {
        var possible: Bool
        var state: String // none | waiting | copying | ready | behind | away
        var machine, at, host: String // this one's address now, then the other one's address and name
        var percent, seen: Int

        var there: Bool { !["none", "waiting"].contains(state) }
        /// How it looks, its sign, and what it means.
        var look: (state: String, symbol: String, words: String) {
            switch state {
            case "none": ("waiting", "plus", tr("Thêm một máy giữ bản sao luôn mới. Hub này hỏng thì máy đó thay."))
            case "waiting": ("waiting", "clock", tr("Đang chờ máy mới nối về."))
            case "copying": ("trouble", "doc.on.doc", percent > 0 ? tr("Đang chép dữ liệu, \(Nodes.percent(Double(percent))).") : tr("Đang chép dữ liệu."))
            case "behind": ("trouble", "clock", tr("Đang đuổi theo dữ liệu mới."))
            case "ready": ("good", "checkmark", tr("Sẵn sàng thay. Dữ liệu ở hai máy giống nhau."))
            default: seen == 0 ? ("trouble", "clock", tr("Đang chờ máy cũ nối lại để làm Hub phụ.")) // right after a change
                : ("lost", "wifi.slash", tr("Hub phụ mất kết nối. Hub này vẫn chạy bình thường.") + " " + tr("Lần cuối thấy \(when(seen))."))
            }
        }
    }

    var news: News?
    var switching = false
    var told = "" // what came of the last button
    var asking = false
    var removing = false

    func load(_ api: API) async {
        guard !switching, let now: News = try? await api.get("/api/second"), !switching else { return } // the page says it when the server is away
        news = now
    }

    func remove(_ api: API) async throws {
        news = try await api.send("DELETE", "/api/second", [String: String]())
        told = tr("Đã gỡ Hub phụ")
    }

    /// The server goes away meanwhile. It comes back at the same address, from the other machine if that one took over.
    func change(_ api: API) async throws {
        guard let from = news?.machine, !switching else { return }
        (switching, told) = (true, "")
        defer { switching = false }
        try await api.perform("POST", "/api/second/switch")
        let start = Date.now
        while Date.now.timeIntervalSince(start) < 180 {
            try? await Task.sleep(for: .seconds(2))
            guard let now: News = try? await api.get("/api/second"), now.machine != from || Date.now.timeIntervalSince(start) > 90 else { continue }
            news = now
            break
        }
        told = news?.machine == from ? tr("Chưa chuyển được, Hub cũ vẫn chạy.") : tr("Đã chuyển sang Hub phụ")
    }
}

struct SecondHubSection: View {
    let api: API
    var second: SecondHub
    @Environment(\.openURL) private var openURL

    var body: some View {
        if let news = second.news, news.possible {
            let look = news.look
            Section {
                VStack(alignment: .leading, spacing: 16) {
                    HStack(alignment: .top, spacing: 0) {
                        machine(tr("Đang chạy"), news.machine) { Disc(symbol: "server.rack", state: "good", size: 56) }
                        Wire(moves: second.switching || news.there && news.state != "away", colour: Nodes.Node.paint(second.switching ? "trouble" : look.state)).frame(height: 56)
                        machine(news.there && !news.host.isEmpty ? news.host : tr("Hub phụ"), news.there ? news.at : tr("Chưa có")) {
                            Disc(symbol: "server.rack", state: look.state, size: 56).overlay(alignment: .topTrailing) { Flag(symbol: look.symbol, state: look.state, own: true) }
                        }
                    }
                    .accessibilityElement(children: .combine)
                    Text(second.switching ? tr("Đang chuyển. Trang này tự nối lại.") : look.words)
                    if !second.told.isEmpty { Text(second.told).font(.headline) }
                    if !second.switching {
                        if news.state == "ready" { WideButton(title: "Chuyển sang Hub phụ") { second.asking = true } }
                        if news.there { WideButton(title: "Gỡ Hub phụ") { second.removing = true } } else {
                            WideButton(title: "Thêm trên bản web") { if let url = URL(string: "/#/manage", relativeTo: api.base) { openURL(url) } }
                            Text("Lệnh cài phải dán vào máy mới, nên làm trên máy tính tiện hơn.").font(.subheadline).foregroundStyle(Color.muted)
                        }
                    }
                }
                .padding(.vertical, 8)
            } header: { TipHeader("Hub phụ", "second") }
        }
    }

    private func machine(_ name: String, _ address: String, @ViewBuilder _ picture: () -> some View) -> some View {
        VStack(spacing: 4) {
            picture().padding(.bottom, 4)
            Text(name).font(.subheadline.weight(.semibold))
            Text(address).font(.caption).foregroundStyle(Color.muted)
        }
        .multilineTextAlignment(.center).frame(width: 116)
    }
}

/// The line between the two machines: dots that move while data goes over it, dashes that stand still otherwise.
private struct Wire: View {
    var moves: Bool
    var colour: Color
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        TimelineView(.animation(minimumInterval: 1 / 30, paused: !moves || reduceMotion)) { now in
            Canvas { canvas, size in
                let path = Path { $0.move(to: CGPoint(x: 4, y: size.height / 2)); $0.addLine(to: CGPoint(x: size.width - 4, y: size.height / 2)) }
                let phase = -now.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 1) * 12
                canvas.stroke(path, with: .color(colour), style: moves ? StrokeStyle(lineWidth: 5, lineCap: .round, dash: [0, 12], dashPhase: phase) : StrokeStyle(lineWidth: 2, dash: [5, 5]))
            }
        }
        .accessibilityHidden(true)
    }
}

/// Keeps the news of the second hub fresh, and asks before it is used or removed.
struct KeepsSecondHub: ViewModifier {
    @Bindable var second: SecondHub
    let api: API
    var on: Bool
    @Binding var error: Error?

    func body(content: Content) -> some View {
        content
            .task {
                guard on else { return }
                repeat { await second.load(api) } while (try? await Task.sleep(for: .seconds(["none", "ready"].contains(second.news?.state) ? 30 : 4))) != nil
            }
            .confirmationDialog("Chuyển sang Hub phụ?", isPresented: $second.asking, titleVisibility: .visible) {
                Button("Chuyển") { run { try await second.change(api) } }
            } message: { Text("Camera và thông báo ngắt khoảng nửa phút. Không mất dữ liệu. Máy này trở thành Hub phụ, và bạn chuyển ngược lại được.") }
            .confirmationDialog("Gỡ Hub phụ?", isPresented: $second.removing, titleVisibility: .visible) {
                Button("Gỡ", role: .destructive) { run { try await second.remove(api) } }
            } message: { Text("Máy đó không nhận dữ liệu mới nữa và không thay được Hub này. Muốn có lại thì phải cài lại.") }
    }

    private func run(_ work: @escaping () async throws -> Void) { Task { do { try await work() } catch { self.error = error } } }
}
