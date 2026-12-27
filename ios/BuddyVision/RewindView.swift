import SwiftUI

nonisolated struct LookbackRequest: Encodable { var x, y, w, h: Double; var until: Int }

/// One search on the server. It runs back through the recordings to when the framed spot last changed.
nonisolated struct Lookback: Codable, Equatable {
    var id: String
    var state: String // running, then found | none | gap | blocked | unclear | moved | unfinished | stopped | failed
    var message: String?
    var start: Int
    var from: Int
    var until: Int
    var at = 0
    var looked = 0
    var sure = false

    /// Whether there is a stretch of time worth playing.
    var hasMoment: Bool { ["found", "gap", "blocked"].contains(state) || state == "unfinished" && from > start }
    var title: String {
        let between = tr("Đổi trong khoảng \(Self.clock(from)) đến \(Self.clock(until))")
        return switch state {
        case "found": tr("\(sure ? tr("Đổi") : tr("Có thể đổi")) lúc khoảng \(Self.clock(until))")
        case "gap", "blocked": between
        case "unfinished": hasMoment ? between : tr("Chưa tìm ra")
        case "none": tr("Không thấy khác ở các mốc đã xem")
        case "moved": tr("Camera đã xoay, không so được")
        case "unclear": tr("Không thấy rõ chỗ này")
        default: tr("Chưa tìm được")
        }
    }
    var note: String {
        switch state {
        case "found": sure ? "" : tr("App không chắc. Hãy xem đoạn này để kiểm tra.")
        case "gap": tr("Lúc đó camera không ghi hình.")
        case "blocked": tr("Lúc đó chỗ này bị che nên không thấy rõ.")
        case "unfinished": tr("App đã hết lượt tìm. Bạn có thể tìm lại với khung sát hơn.")
        case "none": tr("Có thể món đồ bị lấy rồi trả lại trong thời gian ngắn, hoặc đã đổi từ hơn 24 giờ trước.")
        case "moved": tr("Hãy đưa camera về hướng cũ rồi thử lại.")
        case "unclear": tr("Khung nhỏ quá, tối hoặc bị che. Hãy khoanh rộng hơn.")
        default: message ?? tr("Hãy thử lại sau.")
        }
    }
    static func clock(_ time: Int) -> String {
        let date = Date(timeIntervalSince1970: TimeInterval(time))
        return date.formatted(.dateTime.hour().minute()) + (Calendar.current.isDateInToday(date) ? "" : tr(" hôm qua"))
    }
}

/// Rewind: frame a spot in the picture, and the app finds the recording of the moment it changed.
struct RewindView: View {
    /// A result with the frame it belongs to.
    struct Found { var search: Lookback, spot: CGRect }

    let api: API
    var camera: Camera
    var found: Found? = nil // opens at this result instead of a new search
    var play: (Found) -> Void
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var now: UIImage?
    @State private var spot = CGRect(x: 0.38, y: 0.36, width: 0.24, height: 0.28) // parts of the picture
    @State private var heldSpot: CGRect?
    @State private var search: Lookback?
    @State private var pictures: [String: UIImage] = [:]
    @State private var starting = false
    @State private var loading = true
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    if let search {
                        if search.state == "running" { progress(search) } else { result(search) }
                    } else {
                        choose
                    }
                    Text("Hình đã ghi quanh chỗ này được gửi tới dịch vụ AI để so sánh, nhiều nhất 60 lần. Rewind không nhận diện người, và có thể nhầm.")
                        .font(.footnote).foregroundStyle(Color.muted)
                    HelpLink(.rewind)
                }
                .padding()
            }
            .background(Color.page)
            .navigationTitle("Rewind")
            .navigationSubtitle("Tìm checkpoint")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .errorAlert($error)
        }
        .task {
            if let found, search == nil {
                (spot, search) = (found.spot, found.search)
                await picture("before", of: found.search)
                await picture("after", of: found.search)
            }
            await loadNow()
        }
        .task(id: search?.id) { await follow() }
        .onDisappear { stop() }
    }

    // MARK: Choosing

    @ViewBuilder
    private var choose: some View {
        Text("Kéo khung vào chỗ vừa mất, vỡ hoặc bị dời. App tìm ngược trong 24 giờ qua.")
        if let now {
            Image(uiImage: now).resizable().scaledToFit()
                .overlay { GeometryReader { frame(in: $0.size) } }
                .clipShape(.rect(cornerRadius: 18))
                .accessibilityElement(children: .contain)
        } else if loading {
            ProgressView("Đang lấy hình").frame(maxWidth: .infinity, minHeight: 220)
        } else {
            Button("Lấy lại hình") { Task { await loadNow() } }.buttonStyle(.bordered).frame(maxWidth: .infinity, minHeight: 220)
        }
        HStack {
            Text("Cỡ khung").accessibilityHidden(true)
            Spacer()
            Button { resize(1 / 1.25) } label: { Image(systemName: "minus").frame(width: 34, height: 30) }.accessibilityLabel("Khung nhỏ hơn")
            Button { resize(1.25) } label: { Image(systemName: "plus").frame(width: 34, height: 30) }.accessibilityLabel("Khung lớn hơn")
        }
        .buttonStyle(.bordered).disabled(now == nil)
        Button { find(until: 0) } label: { Label("Chỗ này đổi từ lúc nào?", systemImage: "viewfinder").frame(maxWidth: .infinity, minHeight: 34) }
            .prominent().disabled(now == nil || starting)
    }

    private func frame(in size: CGSize) -> some View {
        let box = CGRect(x: spot.minX * size.width, y: spot.minY * size.height, width: spot.width * size.width, height: spot.height * size.height)
        return ZStack(alignment: .topLeading) {
            Path { $0.addRect(CGRect(origin: .zero, size: size)); $0.addRoundedRect(in: box, cornerSize: CGSize(width: 10, height: 10)) }
                .fill(.black.opacity(0.4), style: FillStyle(eoFill: true))
                .contentShape(.rect)
                .gesture(SpatialTapGesture().onEnded { tap in // the frame comes to the finger
                    place(CGRect(x: tap.location.x / size.width - spot.width / 2, y: tap.location.y / size.height - spot.height / 2, width: spot.width, height: spot.height))
                })
                .accessibilityHidden(true)
            RoundedRectangle(cornerRadius: 10).strokeBorder(.white, lineWidth: 3).contentShape(.rect)
                .frame(width: box.width, height: box.height).offset(x: box.minX, y: box.minY)
                .gesture(drag { old, moved in
                    old.offsetBy(dx: moved.width / size.width, dy: moved.height / size.height)
                })
                .accessibilityElement()
                .accessibilityLabel("Khung cần tìm")
                .accessibilityValue("\(Int(spot.midX * 100)) phần trăm từ trái, \(Int(spot.midY * 100)) phần trăm từ trên")
                .accessibilityAction(named: "Sang trái") { place(spot.offsetBy(dx: -0.1, dy: 0)) }
                .accessibilityAction(named: "Sang phải") { place(spot.offsetBy(dx: 0.1, dy: 0)) }
                .accessibilityAction(named: "Lên trên") { place(spot.offsetBy(dx: 0, dy: -0.1)) }
                .accessibilityAction(named: "Xuống dưới") { place(spot.offsetBy(dx: 0, dy: 0.1)) }
            Circle().fill(.white).frame(width: 20, height: 20).shadow(radius: 2).frame(width: 44, height: 44).contentShape(.rect)
                .offset(x: box.maxX - 22, y: box.maxY - 22)
                .gesture(drag { old, moved in
                    CGRect(x: old.minX, y: old.minY, width: min(old.width + moved.width / size.width, 1 - old.minX), height: min(old.height + moved.height / size.height, 1 - old.minY))
                })
                .accessibilityHidden(true) // the two buttons below do the same
        }
    }

    private func drag(_ change: @escaping (CGRect, CGSize) -> CGRect) -> some Gesture {
        DragGesture(minimumDistance: 0, coordinateSpace: .global)
            .onChanged {
                let old = heldSpot ?? spot
                heldSpot = old
                place(change(old, $0.translation))
            }
            .onEnded { _ in heldSpot = nil }
    }

    private func place(_ wanted: CGRect) {
        let width = min(1, max(0.06, wanted.width)), height = min(1, max(0.08, wanted.height))
        spot = CGRect(x: min(1 - width, max(0, wanted.minX)), y: min(1 - height, max(0, wanted.minY)), width: width, height: height)
    }

    private func resize(_ by: Double) {
        place(CGRect(x: spot.midX - spot.width * by / 2, y: spot.midY - spot.height * by / 2, width: spot.width * by, height: spot.height * by))
    }

    // MARK: Searching

    @ViewBuilder
    private func progress(_ search: Lookback) -> some View {
        HStack(spacing: 10) {
            ProgressView()
            Text(search.at == 0 ? "Đang tua ngược" : "Đang xem hình lúc \(Lookback.clock(search.at))").font(.headline).monospacedDigit()
        }
        .accessibilityElement(children: .combine)
        ZStack {
            Color(.tertiarySystemFill)
            if let picture = pictures["current"] { Image(uiImage: picture).resizable().scaledToFit() }
        }
        .frame(height: 260).clipShape(.rect(cornerRadius: 18)).accessibilityHidden(true)
        VStack(spacing: 6) {
            GeometryReader { box in
                let x = { (time: Int) in box.size.width * Double(time - search.start) / 86400 }
                Capsule().fill(Color(.tertiarySystemFill))
                Capsule().fill(.tint.opacity(0.55)).frame(width: max(8, x(search.until) - x(search.from))).offset(x: x(search.from))
                if search.at > 0 { Capsule().fill(.primary).frame(width: 3, height: 26).offset(x: x(search.at) - 1.5, y: -4) }
            }
            .frame(height: 18)
            Text(search.from > search.start ? "Đổi trong khoảng \(Lookback.clock(search.from)) đến \(Lookback.clock(search.until)), đang thu hẹp"
                : search.looked == 0 ? "Đang mở bản ghi" : "Từ \(Lookback.clock(search.until)) đến giờ vẫn như hiện tại").font(.subheadline).frame(maxWidth: .infinity, alignment: .leading)
            HStack { Text("24 giờ trước"); Spacer(); Text("Bây giờ") }.font(.footnote).foregroundStyle(Color.muted)
        }
        .animation(reduceMotion ? nil : .smooth, value: search)
        .accessibilityHidden(true)
        Button { again() } label: { Label("Dừng", systemImage: "stop.fill").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
    }

    @ViewBuilder
    private func result(_ search: Lookback) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(search.title).font(.title2.bold()).accessibilityAddTraits(.isHeader)
            if !search.note.isEmpty { Text(search.note) }
        }
        if search.hasMoment {
            HStack(alignment: .top, spacing: 12) {
                side("before", tr("Trước, \(Lookback.clock(search.from))"))
                side("after", tr("Sau, \(Lookback.clock(search.until))"))
            }
            Button { play(Found(search: search, spot: spot)); dismiss() } label: { Label("Xem đoạn này", systemImage: "play.fill").frame(maxWidth: .infinity, minHeight: 34) }.prominent()
            Button { find(until: search.from) } label: { Text("Chưa đúng, tìm sớm hơn").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered).disabled(starting)
        }
        Button { again() } label: { Text("Chọn chỗ khác").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
    }

    @ViewBuilder
    private func side(_ name: String, _ label: String) -> some View {
        if let picture = pictures[name] {
            VStack(alignment: .leading, spacing: 6) {
                Image(uiImage: picture).resizable().scaledToFit().clipShape(.rect(cornerRadius: 14))
                Text(label).font(.footnote).foregroundStyle(Color.muted)
            }
            .accessibilityElement(children: .ignore).accessibilityLabel(label)
        }
    }

    // MARK: Server

    private func loadNow() async {
        guard now == nil else { return }
        loading = true
        defer { loading = false }
        do { now = UIImage(data: try await api.data("GET", "/api/cameras/\(camera.id)/snapshot")) } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func find(until: Int) {
        starting = true
        Task {
            defer { starting = false }
            do {
                let next: Lookback = try await api.send("POST", "/api/cameras/\(camera.id)/lookback", LookbackRequest(x: spot.minX, y: spot.minY, w: spot.width, h: spot.height, until: until))
                pictures = [:]
                search = next
            } catch { self.error = error }
        }
    }

    /// Asks every second how far the search is, until it ends.
    private func follow() async {
        var failures = 0
        while let current = search, current.state == "running", !Task.isCancelled {
            do {
                let next: Lookback = try await api.get("/api/lookbacks/\(current.id)")
                if next.looked > current.looked { await picture("current", of: next) }
                if next.hasMoment, next.state != "running" { await picture("before", of: next); await picture("after", of: next) }
                guard search?.id == next.id, !Task.isCancelled else { return }
                search = next
                failures = 0
            } catch where error.isCancellation { return } catch {
                failures += 1
                if failures == 5 { search = nil; self.error = error; return }
            }
            try? await Task.sleep(for: .seconds(1))
        }
    }

    private func picture(_ name: String, of search: Lookback) async {
        if let data = try? await api.data("GET", "/api/lookbacks/\(search.id)/pictures/\(name)"), let image = UIImage(data: data) { pictures[name] = image }
    }

    private func again() {
        stop()
        search = nil
    }

    private func stop() {
        guard let search, search.state == "running" else { return }
        Task { try? await api.perform("DELETE", "/api/lookbacks/\(search.id)") }
    }
}
