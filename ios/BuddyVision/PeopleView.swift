import SwiftUI

// Who the cameras saw lately. The server puts the pictures of one person together, somebody gives them a name, and from then on
// the app knows them: by the clothes of that day, or for longer by the face, when they agreed to it.

nonisolated struct People: Codable {
    nonisolated struct Group: Codable, Identifiable, Equatable {
        var id: Int
        var subjectId: Int // 0: nobody named them
        var name: String
        var face: Bool // known by the face
        var clear: Bool // a picture shows the face well
        var count: Int
        var at: Int
        var cameras: [String]
        var pictures: [Int] // the best ones
        var sure: Bool // somebody confirmed the name
        var maybeId: Int? // looks like them on earlier days; only while subjectId is 0
        var maybe: String?
        var percent: Int? // how often guesses like it were right; 0 while nobody knows

        var who: Int { subjectId > 0 ? subjectId : maybeId ?? 0 }
        var called: String { subjectId > 0 ? name : maybe ?? "" }
        var title: String { who == 0 ? tr("Chưa rõ là ai") : sure ? called : tr("Có thể là \(called)") }
    }
    nonisolated struct Score: Codable, Equatable {
        var at: Int? // when the week began
        var right, all: Int // guesses somebody answered
        var share: Double { all == 0 ? 0 : Double(right) / Double(all) }
        var points: Int { Int((share * 100).rounded()) }
        var rate: String { share.formatted(.percent.precision(.fractionLength(0))) }
    }
    var ready: Bool // this server can look for people
    var on: Bool
    var off: [String] // cameras left alone
    var failed: Bool
    var tookMs: Int
    var leftOut: Int
    var groups: [Group]
    var weeks: [Score]? // the last 7 days at the end
    var needed: Int? // answers missing before there are percentages
}

/// Người và vật quen: who was seen on top, then the rest of the page.
struct PeopleList<Rest: View>: View {
    let api: API
    var known: [Subject]? // a change of these asks again
    var changed: () async -> Void
    @ViewBuilder var rest: Rest
    @Environment(Session.self) private var session
    @State private var now: People?
    @State private var cameras: [Camera] = []
    @State private var all = false
    @State private var naming: People.Group?
    @State private var named: Subject? // somebody new, asked for the face once the names are gone
    @State private var facing: Subject?
    @State private var removing: People.Group?
    @State private var busy = false
    @State private var problem: String?
    @State private var error: Error?

    private nonisolated struct Change: Encodable { var on: Bool; var off: [String] }

    var body: some View {
        SoftList {
            Section {
                if let now { rows(now) } else if let problem {
                    Text(problem).foregroundStyle(Color.muted)
                    Button("Thử lại") { Task { await load() } }
                } else { ProgressView().frame(maxWidth: .infinity) }
            } header: { TipHeader("Camera vừa thấy ai", "people") }
            .disabled(busy)
            rest
        }
        .task(id: known) { await load() }
        .sheet(item: $naming, onDismiss: { (facing, named) = (named, nil) }) { one in
            WhoPicker(api: api, group: one) { subject in
                try await api.perform("PUT", "/api/people/\(one.id)", ["subjectId": subject.id])
                named = try await (api.get("/api/subjects") as [Subject]).first { $0.id == subject.id && $0.faces == 0 } // with the pictures just named
                await fresh()
            }
        }
        .sheet(item: $facing) { HouseholdFace(api: api, subject: $0) { await fresh() } }
        .confirmationDialog("Xoá ảnh của người này?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { one in
            Button("Xoá", role: .destructive) { run { try await api.perform("DELETE", "/api/people/\(one.id)") } }
        } message: { _ in Text("App quên các ảnh đã gom của lần này. Sự kiện vẫn còn.") }
        .errorAlert($error)
    }

    @ViewBuilder
    private func rows(_ now: People) -> some View {
        if session.role == .admin, now.ready {
            Toggle(isOn: Binding(get: { now.on }, set: { on in self.now?.on = on; save(on, now.off) })) {
                Text("Tự tìm và nhận ra người")
                if now.on, now.tookMs > 0 { Text("Máy chủ mất \((Double(now.tookMs) / 1000).formatted(.number.precision(.fractionLength(0 ... 1)))) giây cho mỗi ảnh.") }
            }
            if now.on {
                NavigationLink { cameraList(now) } label: { LabeledContent("Tìm người ở camera nào", value: "\(cameras.filter { !now.off.contains($0.id) }.count)/\(cameras.count)") }
            }
        }
        if now.on, now.ready, let weeks = now.weeks, let week = weeks.last { ScoreRow(weeks: weeks, week: week, needed: now.needed ?? 0) }
        if !now.ready { Label("Bản máy chủ này chưa có phần tìm người. Hãy bấm Cập nhật trong Cài đặt.", systemImage: "exclamationmark.triangle") }
        else if now.failed { Label("Lần tìm người gần nhất bị lỗi. Máy chủ tự thử lại khi camera thấy chuyển động.", systemImage: "exclamationmark.triangle") }
        else if now.leftOut > 0 { Label("Hôm nay máy chủ bận nên bỏ qua \(String(now.leftOut)) lượt. Hãy bớt camera cần tìm người.", systemImage: "exclamationmark.triangle") }
        if !now.on, session.role != .admin { Text("Quản trị viên đang tắt phần này.").foregroundStyle(Color.muted) }
        if now.on, now.ready, now.groups.isEmpty { Text("Chưa thấy ai trong 3 ngày qua. Khi camera thấy chuyển động, app tự tìm người và gom ảnh vào đây.").foregroundStyle(Color.muted) }
        ForEach(all ? now.groups : Array(now.groups.prefix(6))) { row($0) }
        if !all, now.groups.count > 6 { Button("Xem thêm \(String(now.groups.count - 6)) người") { all = true } }
    }

    private func row(_ one: People.Group) -> some View {
        let guess = one.who > 0 && !one.sure, who = known?.first { $0.id == one.who }
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 12) {
                PersonPicture(api: api, id: one.pictures.first).frame(width: 56, height: 72).clipShape(.rect(cornerRadius: 10))
                VStack(alignment: .leading) {
                    HStack { Text(one.title).font(.headline); AdminBadge(text: who?.mark(session.user)) }
                    Group {
                        if guess { Text(why(one)) }
                        Text(one.count > 1 ? tr("\(String(one.count)) lần, gần nhất \(when(one.at))") : when(one.at))
                        Text(one.cameras.map { id in cameras.first { $0.id == id }?.name ?? id }.joined(separator: ", "))
                    }
                    .font(.subheadline).foregroundStyle(Color.muted)
                }
                .accessibilityElement(children: .combine)
                Spacer(minLength: 0)
                if session.role != .viewer {
                    Menu {
                        if one.who > 0 { Button("Đổi tên", systemImage: "pencil") { naming = one } }
                        Button("Xoá ảnh này", systemImage: "trash", role: .destructive) { removing = one }
                    } label: { Label("Tuỳ chọn cho \(one.title)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
                }
            }
            if session.role != .viewer {
                if guess {
                    HStack(spacing: 12) {
                        if session.role == .admin || (who?.adminId ?? 0) == 0 { Button { answer(one, one.who) } label: { Text("Đúng").frame(maxWidth: .infinity, minHeight: 30) }.prominent().accessibilityLabel("Đúng là \(one.called)") }
                        Button { answer(one, 0) } label: { Text("Không phải").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered).tint(.primary).accessibilityLabel("Không phải \(one.called)")
                    }
                } else if one.who == 0 {
                    Button { naming = one } label: { Label("Đặt tên", systemImage: "tag").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered)
                }
            }
        }
    }

    private func why(_ one: People.Group) -> String {
        (one.subjectId == 0 ? tr("giống những lần trước, chờ bạn xác nhận") : one.face ? tr("nhận ra khuôn mặt") : tr("giống quần áo hôm nay")) + ((one.percent ?? 0) > 0 ? ", " + tr("đúng khoảng \("\(one.percent ?? 0)%")") : "")
    }

    private func cameraList(_ now: People) -> some View {
        SoftList {
            Section {
                ForEach(cameras) { camera in
                    Toggle(camera.name, isOn: Binding(get: { self.now?.off.contains(camera.id) != true }, set: { on in
                        guard var off = self.now?.off else { return }
                        if on { off.removeAll { $0 == camera.id } } else { off.append(camera.id) }
                        self.now?.off = off
                        save(now.on, off)
                    }))
                }
            } footer: { Text("Bỏ chọn phòng riêng, hoặc camera nhìn ra đường đông người.") }
        }
        .navigationTitle("Tìm người ở camera nào").navigationBarTitleDisplayMode(.inline)
        .errorAlert($error)
    }

    private func answer(_ one: People.Group, _ subject: Int) { run { try await api.perform("PUT", "/api/people/\(one.id)", ["subjectId": subject]) } }
    private func save(_ on: Bool, _ off: [String]) { run { try await api.perform("PUT", "/api/people", Change(on: on, off: off)) } }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
            await fresh()
        }
    }

    private func fresh() async {
        await load()
        await changed()
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            now = try await api.get("/api/people")
            problem = nil
        } catch where !error.isCancellation { problem = error.localizedDescription } catch {}
    }
}

extension Subject {
    /// How often the guesses about them were right, and whether that is getting better.
    var progress: String? {
        let enough = 10 // answers; fewer say nothing
        guard let recent, recent.all > 0 else { return nil }
        if recent.all < enough { return tr("Mới có \(String(recent.all)) lần trả lời trong 30 ngày qua, cần \(String(enough)) lần để tính tỉ lệ") }
        let now = tr("Đoán đúng \(recent.rate) trong 30 ngày qua")
        guard let before, before.all >= enough else { return now }
        let change = recent.points - before.points
        return now + (change >= 5 ? tr(", tốt lên từ \(before.rate)") : change <= -5 ? tr(", kém đi từ \(before.rate)") : tr(", như 30 ngày trước đó"))
    }
}

/// The share of right guesses, week by week.
private struct ScoreRow: View {
    var weeks: [People.Score]
    var week: People.Score
    var needed: Int

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .top) {
                VStack(alignment: .leading) {
                    Text(week.all > 0 ? tr("Đoán đúng \(week.rate) trong 7 ngày qua") : tr("Tỉ lệ đoán đúng")).font(.headline)
                    Group {
                        if week.all == 0 { Text("Bấm Đúng hoặc Không phải khi app đoán tên, tỉ lệ sẽ hiện ở đây.") } else {
                            Text(tr("\(String(week.right)) trong \(String(week.all)) lần bạn trả lời.") + (weeks.dropLast().last.map { $0.all > 0 ? " " + tr("7 ngày trước đó \($0.rate).") : "" } ?? ""))
                            if needed > 0 { Text("Cần thêm \(String(needed)) lần trả lời để hiện tỉ lệ cạnh mỗi tên.") }
                        }
                    }
                    .font(.subheadline).foregroundStyle(Color.muted)
                }
                Spacer()
                Tip("learning").padding(.vertical, -12).padding(.trailing, -10)
            }
            if weeks.filter({ $0.all > 0 }).count > 1 {
                HStack(alignment: .bottom, spacing: 2) { ForEach(Array(weeks.drop { $0.all == 0 }.enumerated()), id: \.offset) { bar($0.element) } }.dynamicTypeSize(...DynamicTypeSize.xLarge)
            }
        }
    }

    private func bar(_ one: People.Score) -> some View {
        let day = Date(timeIntervalSince1970: TimeInterval(one.at ?? 0)).formatted(.dateTime.day().month(.defaultDigits)), now = one == week
        return VStack(spacing: 4) {
            Text(one.all > 0 ? one.rate : "–").fontWeight(now ? .semibold : .regular)
            UnevenRoundedRectangle(topLeadingRadius: 4, topTrailingRadius: 4).fill(now ? AnyShapeStyle(.tint) : AnyShapeStyle(Color.muted)).frame(width: 22, height: 72 * one.share)
            Text(day).fontWeight(now ? .semibold : .regular)
        }
        .font(.caption).monospacedDigit().lineLimit(1).fixedSize(horizontal: true, vertical: false).frame(maxWidth: .infinity)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(one.all > 0 ? tr("7 ngày từ \(day): đúng \(one.rate), \(String(one.right)) trong \(String(one.all)) lần") : tr("7 ngày từ \(day): chưa có câu trả lời"))
    }
}

/// The face of somebody in the household.
struct HouseholdFace: View {
    let api: API
    var subject: Subject
    var kid = false // known to be a child, so only a parent can agree
    var done: () async -> Void
    @State private var child: Bool?

    var body: some View {
        if let child {
            let guardian = ("guardian", tr("\(subject.name) là trẻ em. Tôi là bố mẹ hoặc người giám hộ và đồng ý cho app nhớ khuôn mặt của bé."))
            FaceForm(api: api, name: subject.name, faces: subject.faces ?? 0, path: "/api/subjects/\(subject.id)/faces", help: "people",
                     consents: child ? [guardian] : [("self", tr("\(subject.name) là người lớn và đã đồng ý cho app nhớ khuôn mặt.")), guardian],
                     notes: [tr("App chỉ giữ dãy số mô tả khuôn mặt, đã mã hoá, trên máy chủ này. Không gửi đi đâu.")],
                     loses: tr("Từ ngày mai app không tự nhận ra người này nữa. Tên trên các sự kiện cũ vẫn còn."), seen: subject.faceSeen ?? [], done: done)
        } else {
            ProgressView().task { child = kid ? true : (try? await api.get("/api/children") as Children)?.children.contains { $0.id == subject.id } ?? false } // the server checks again
        }
    }
}

struct PersonPicture: View {
    let api: API
    var id: Int?
    @State private var image: UIImage?

    var body: some View {
        Color(.tertiarySystemFill)
            .overlay { if let image { Image(uiImage: image).resizable().scaledToFill() } else { Image(systemName: "person").foregroundStyle(.tint) } }
            .clipped().accessibilityHidden(true)
            .task(id: id) { if let id, let data = try? await api.data("GET", "/api/people/pictures/\(id)") { image = UIImage(data: data) } }
    }
}

private struct WhoPicker: View {
    let api: API
    var group: People.Group
    var pick: (Subject) async throws -> Void
    @Environment(\.dismiss) private var dismiss
    @Environment(Session.self) private var session
    @State private var known: [Subject]?
    @State private var adding: Subject?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftList {
                Section { ScrollView(.horizontal) { HStack { ForEach(group.pictures, id: \.self) { PersonPicture(api: api, id: $0).frame(width: 84, height: 112).clipShape(.rect(cornerRadius: 10)) } } }.scrollIndicators(.hidden) }
                Section {
                    ForEach(known ?? []) { subject in
                        Button { choose(subject) } label: { Label(subject.name, systemImage: "person").frame(minHeight: 34) }
                    }
                    if known == nil { ProgressView() }
                    Button("Thêm tên mới", systemImage: "plus") { adding = Subject(kind: "person", faces: 0) }
                }
            }
            .disabled(busy)
            .navigationTitle("Đây là ai?").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } } }
            .sheet(item: $adding) { SubjectForm(api: api, kinds: ["person"], subject: $0) { saved in
                try await pick(saved)
                dismiss()
            } }
            .task { do { known = (try await api.get("/api/subjects") as [Subject]).filter { $0.kind == "person" && (session.role == .admin || ($0.adminId ?? 0) == 0) } } catch where !error.isCancellation { self.error = error } catch {} }
            .errorAlert($error)
        }
    }

    private func choose(_ subject: Subject) {
        busy = true
        Task {
            defer { busy = false }
            do { try await pick(subject); dismiss() } catch { self.error = error }
        }
    }
}
