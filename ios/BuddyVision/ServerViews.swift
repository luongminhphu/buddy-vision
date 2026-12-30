import AuthenticationServices
import SwiftUI
import UniformTypeIdentifiers

// What an admin does with the server itself: new versions, backups, the ways to sign in, and what went wrong.

/// Copies a text and says so for a moment.
struct CopyButton: View {
    var title: LocalizedStringKey
    var text: String
    @State private var copied = 0

    var body: some View {
        Button {
            UIPasteboard.general.string = text
            copied += 1
            AccessibilityNotification.Announcement(tr("Đã sao chép")).post()
        } label: { Label(copied > 0 ? "Đã sao chép" : title, systemImage: copied > 0 ? "checkmark" : "doc.on.doc").frame(maxWidth: .infinity, minHeight: 30) }
        .task(id: copied) {
            guard copied > 0, (try? await Task.sleep(for: .seconds(3))) != nil else { return }
            copied = 0
        }
    }
}

/// The wide button of a form, which shows that it is at work.
struct GoButton: View {
    var title: LocalizedStringKey
    var busy: Bool
    var role: ButtonRole?
    var action: () -> Void

    var body: some View {
        Button(role: role, action: action) { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text(title).frame(maxWidth: .infinity, minHeight: 30) } }.prominent()
    }
}

// MARK: - New versions

nonisolated struct ServerUpdate: Codable {
    nonisolated struct Notes: Codable, Identifiable {
        var version: String
        var date: Int
        var title: String
        var new, better, fixed: [String]?
        var id: String { version }
        var groups: [(String, [String])] { [(tr("Mới"), new ?? []), (tr("Cải thiện"), better ?? []), (tr("Đã sửa"), fixed ?? [])].filter { !$0.1.isEmpty } }
    }
    var possible: Bool // false in Kubernetes, which has its own way
    var installed: Bool
    var silent: Bool // the helper on the server stopped reporting
    var phase: String // saving, asked, fetching, building, trying (on the second hub), restarting, done, failed or empty
    var progress: Int? // of the download, in percent; 0 when it isn't known
    var reason: String
    var at, running, latest, checkedAt: Int
    var changes: [String]
    // Numbers came with 1.16.0.
    var version: String?
    var next: String? // empty from an older helper on the server; the same number when only the inside changed
    var news: [Notes]? // of the versions after this one
    var releases: [Notes]? // of this one and those before
    var isNew: Bool { installed && !changes.isEmpty }
    var isBusy: Bool { ["saving", "asked", "fetching", "building", "trying", "restarting"].contains(phase) }
    /// The last update ended well, not long ago.
    var isUpdated: Bool { phase == "done" && !isNew && Date().timeIntervalSince1970 - Double(at) < 86400 }
}

struct UpdateView: View {
    let api: API
    @State private var now: ServerUpdate?
    @State private var waiting = 0 // for a look at new versions that began then
    @State private var asking = false
    @State private var sending = false
    @State private var lost: Date? // since when the server is silent during an update
    @State private var error: Error?

    private static let command = "cd ~/buddy-vision/deploy/docker && git pull origin main && sh updater.sh install"

    var body: some View {
        SoftForm {
            if let now {
                if !now.possible || !now.installed, let version = now.version { LabeledContent("Đang dùng", value: version) }
                if !now.possible { Text("Máy chủ này chạy trong Kubernetes, nên được cập nhật ở đó.") } else if !now.installed {
                    install("Máy chủ chưa có bộ cập nhật. Chỉ cần cài một lần, sau đó mọi bản mới đều cập nhật bằng một nút ở đây.")
                } else { versions(now) }
                if let all = now.releases, !all.isEmpty {
                    Section("Ghi chú phát hành") {
                        ForEach(all.prefix(5)) { Release(notes: $0, isOpen: $0.id == all[0].id && now.news?.isEmpty != false) }
                        if all.count > 5 { DisclosureGroup("Các phiên bản trước (\(String(all.count - 5)))") { ForEach(all.dropFirst(5)) { Release(notes: $0) } } }
                    }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Cập nhật").navigationBarTitleDisplayMode(.inline).tip("update")
        .confirmationDialog(asks, isPresented: $asking, titleVisibility: .visible) { Button("Cập nhật", action: start) } message: {
            Text("Việc này thường mất vài phút. Camera vẫn chạy trong lúc chuẩn bị, rồi mất hình khoảng một phút. Dữ liệu được sao lưu trước, và máy chủ tự quay lại bản cũ nếu bản mới không chạy.")
        }
        .errorAlert($error)
        .task {
            await load()
            lookAgain()
            while (try? await Task.sleep(for: .seconds(2))) != nil {
                if now?.isBusy == true || waiting > 0 { await load(quiet: true) } else { lookAgain() }
            }
        }
    }

    @ViewBuilder
    private func versions(_ now: ServerUpdate) -> some View {
        Section {
            if now.isBusy {
                UpdateProgress(now: now, lost: lost)
            } else {
                LabeledContent("Đang dùng", value: now.version ?? tr("Bản \(when(now.running))"))
                if now.isNew { LabeledContent("Bản mới", value: fresh(now)) }
                LabeledContent("Kiểm tra gần nhất", value: when(now.checkedAt))
                if now.phase == "failed" { Label { Text(verbatim: "\(tr("Lần cập nhật \(when(now.at)) không xong.")) \(now.reason)") } icon: { Image(systemName: "exclamationmark.triangle") } }
                if now.isUpdated, let version = now.version {
                    Label {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("Đã cập nhật lên phiên bản \(version)").fontWeight(.semibold)
                            Text("Xong \(when(now.at)). Máy chủ đã tự kiểm tra, bản mới chạy tốt.").font(.subheadline).foregroundStyle(Color.muted)
                        }
                    } icon: { Image(systemName: "checkmark.circle.fill") }
                }
                if now.isNew { GoButton(title: now.phase == "failed" ? "Thử lại" : "Cập nhật", busy: sending) { asking = true }.disabled(sending) } else if waiting > 0 { Text("Đang tìm bản mới") } else if !now.isUpdated { Label("Đang dùng bản mới nhất", systemImage: "checkmark.circle") }
                if now.isNew, now.next == now.version, now.version != nil { Text("Bản này chỉ thay đổi bên trong, cách dùng không đổi.").font(.subheadline).foregroundStyle(Color.muted) }
                Button { look() } label: {
                    HStack {
                        Label("Kiểm tra ngay", systemImage: "arrow.clockwise")
                        if waiting > 0 { ProgressView().accessibilityLabel("Đang kiểm tra") }
                    }
                }
                .disabled(waiting > 0)
            }
        }
        if now.silent { install("Bộ cập nhật trên máy chủ đã ngừng trả lời. Hãy cài lại.") }
        if let news = now.news, !news.isEmpty {
            Section("Có gì trong bản mới") { ForEach(news) { Release(notes: $0, isOpen: $0.id == news[0].id) } }
        } else if now.isNew, now.version == nil {
            DisclosureGroup("Có gì mới (\(now.changes.count))") {
                VStack(alignment: .leading, spacing: 8) { ForEach(now.changes.indices, id: \.self) { Text(verbatim: "• \(now.changes[$0])") } }
                    .font(.subheadline).environment(\.locale, Locale(identifier: "en"))
            }
        }
    }

    private var asks: String {
        guard let now, let next = now.next, !next.isEmpty, next != now.version else { return tr("Cập nhật Buddy Vision?") }
        return tr("Cập nhật lên phiên bản \(next)?")
    }

    private func fresh(_ now: ServerUpdate) -> String {
        guard let next = now.next, !next.isEmpty else { return tr("Bản \(when(now.latest))") }
        return next == now.version ? tr("Bản dựng lại của \(next)") : next
    }

    private func install(_ why: LocalizedStringKey) -> some View {
        Section {
            Text(why)
            Steps(list: [tr("Đăng nhập vào máy chủ như lúc cài đặt."), tr("Dán lệnh dưới đây. Máy hỏi mật khẩu của tài khoản máy chủ một lần.")]).font(.subheadline)
            Text(verbatim: Self.command).font(.subheadline.monospaced()).textSelection(.enabled)
            ShareLink(item: Self.command) { Text("Gửi lệnh sang máy tính").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
        } footer: { Text("Nếu code nằm ở thư mục khác, hãy đổi phần đầu của lệnh.") }
    }

    private func load(quiet: Bool = false) async {
        do {
            let fresh: ServerUpdate = try await api.get("/api/update")
            if sending, !fresh.isBusy { return } // read before the server had heard of it
            lost = nil
            if fresh.checkedAt >= waiting || Int(Date().timeIntervalSince1970) - waiting > 90 { waiting = 0 }
            now = fresh
        } catch {
            if error.isCancellation { return }
            if now?.isBusy == true { lost = lost ?? .now } else if !quiet { self.error = error } // while it restarts it doesn't answer, which is no failure
        }
    }

    private func look(quiet: Bool = false) {
        waiting = Int(Date().timeIntervalSince1970) - 5
        Task { do { try await api.perform("POST", "/api/update/check") } catch { if !quiet { (waiting, self.error) = (0, error) } } } // quiet: still waits, so that it isn't asked again at once
    }

    /// The page looks for a new version by itself when the last look is over 5 minutes old.
    private func lookAgain() {
        guard waiting == 0, let now, now.installed, !now.silent, !now.isBusy, Int(Date().timeIntervalSince1970) - now.checkedAt >= 300 else { return }
        look(quiet: true)
    }

    private func start() {
        sending = true
        now?.phase = "saving" // at once: the backup alone may take a minute
        Task {
            var refusal: Error?
            do { try await api.perform("POST", "/api/update") } catch { refusal = error }
            sending = false
            await load()
            // Without a connection the server may be at it all the same.
            if let refusal, (refusal as? APIError)?.code != "offline", !refusal.isCancellation, now?.phase != "failed" { error = refusal }
        }
    }
}

/// How far an update is, one stretch for each thing the server does.
private struct UpdateProgress: View {
    var now: ServerUpdate
    var lost: Date?
    @Environment(\.dynamicTypeSize) private var size
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var here: Int { now.phase == "saving" ? 0 : ["trying", "restarting"].contains(now.phase) ? 2 : 1 }
    private var share: Double? { now.phase == "fetching" ? now.progress.flatMap { $0 > 0 ? Double(min($0, 100)) / 100 : nil } : nil }
    private var stages: [(String, String)] {
        [(tr("Sao lưu"), "externaldrive"), (now.phase == "building" ? tr("Dựng bản mới") : tr("Tải bản mới"), "arrow.down.circle"), (tr("Khởi động lại"), "arrow.clockwise")]
    }
    private var title: String {
        guard let next = now.next, !next.isEmpty, next != now.version || now.phase == "restarting" else { return tr("Đang cập nhật Buddy Vision") }
        return tr("Đang cập nhật lên phiên bản \(next)")
    }
    private var says: String {
        if let lost, Date().timeIntervalSince(lost) > 300 { return tr("Máy chủ chưa trả lời đã hơn 5 phút. Hãy xem máy chủ có điện và có mạng không. Trang vẫn tự thử lại.") }
        if lost != nil, now.phase != "restarting" { return tr("Chưa liên lạc được với máy chủ. Có thể máy chủ đang khởi động lại. Trang tự nối lại.") }
        return switch now.phase {
        case "saving": tr("Đang sao lưu dữ liệu hiện tại. Camera vẫn chạy.")
        case "asked": tr("Đang gọi bộ cập nhật. Camera vẫn chạy.")
        case "fetching": tr("Đang tải bản mới. Camera vẫn chạy.")
        case "building": tr("Chưa có bản dựng sẵn nên máy chủ tự dựng, có thể mất hơn một giờ. Camera vẫn chạy.")
        case "trying": tr("Đang thử bản mới trên Hub phụ. Camera vẫn chạy.")
        default: tr("Đang chuyển sang bản mới. Camera mất hình khoảng một phút.")
        }
    }

    var body: some View {
        let percent = share?.formatted(.percent.precision(.fractionLength(0))) ?? ""
        let step = tr("Bước \(String(here + 1)) trên 3: \(stages[here].0)")
        let layout = size.isAccessibilitySize ? AnyLayout(VStackLayout(alignment: .leading, spacing: 12)) : AnyLayout(HStackLayout(alignment: .top, spacing: 6))
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .firstTextBaseline) { Text(title).font(.headline); Spacer(); Text(verbatim: percent).fontWeight(.semibold).monospacedDigit() }
            layout {
                ForEach(0 ..< 3, id: \.self) { i in
                    VStack(alignment: .leading, spacing: 8) {
                        bar(i)
                        Image(systemName: i < here ? "checkmark" : stages[i].1).foregroundStyle(i < here ? Color.accentColor : i == here ? Color.alertText : Color.muted)
                        Text(verbatim: stages[i].0).fontWeight(i == here ? .semibold : .regular).foregroundStyle(i > here ? Color.muted : Color.primary)
                    }
                    .font(.subheadline).frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .animation(reduceMotion ? nil : .smooth(duration: 0.8), value: share)
            .accessibilityElement().accessibilityLabel(title).accessibilityValue(percent.isEmpty ? step : "\(step), \(percent)")
            .accessibilityIdentifier("update-progress")
            Text(says).font(.subheadline)
            if here < 2 { Text("Có thể đóng trang này. Máy chủ vẫn làm tiếp.").font(.subheadline).foregroundStyle(Color.muted) }
        }
        .padding(.vertical, 4)
    }

    /// Full when done. How long the one that runs takes is mostly unknown, so then a light passes through it.
    private func bar(_ i: Int) -> some View {
        GeometryReader { box in
            let width = box.size.width
            if i < here { Capsule().fill(Color.accentColor) } else if i == here {
                if let share { Capsule().fill(Color.alert).frame(width: width * share) } else if reduceMotion { Capsule().fill(Color.alert.opacity(0.5)) } else {
                    TimelineView(.animation) { time in
                        let turn = time.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 1.7) / 1.7
                        Capsule().fill(Color.alert).frame(width: width * 0.45).offset(x: width * (turn * 1.45 - 0.45))
                    }
                }
            }
        }
        .frame(height: 8).background(Color.muted.opacity(0.25)).clipShape(Capsule())
    }
}

private struct Release: View {
    var notes: ServerUpdate.Notes
    @State var isOpen = false

    var body: some View {
        DisclosureGroup(isExpanded: $isOpen) {
            VStack(alignment: .leading, spacing: 10) {
                ForEach(notes.groups, id: \.0) { title, list in
                    VStack(alignment: .leading, spacing: 6) {
                        Text(title).font(.subheadline.weight(.semibold))
                        ForEach(list, id: \.self) { Text(verbatim: "• \($0)").font(.subheadline) }
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack { Text(verbatim: notes.version).font(.headline); Spacer(); Text(Date(timeIntervalSince1970: TimeInterval(notes.date)).formatted(date: .numeric, time: .omitted)).font(.subheadline).foregroundStyle(Color.muted) }
                Text(verbatim: notes.title).font(.subheadline)
            }
            .accessibilityElement(children: .combine)
        }
    }
}

// MARK: - Backups

nonisolated struct Backups: Codable {
    nonisolated struct Saved: Codable, Identifiable {
        var name: String
        var kind: String // night, or undo: made before something big
        var at, size: Int
        var id: String { name }
    }

    var possible: Bool // the server has a disk for them
    var failed: Bool // the last nightly one
    var askCode: Bool // otherwise the server wants a recent sign-in
    var backups: [Saved]
    var plan: Plan?

    /// When the server backs up by itself.
    nonisolated struct Plan: Codable, Equatable {
        var on: Bool
        var hour, weekday, keep: Int // on the server's clock; weekday is -1 for every day, 0 for Sunday
        var remove: Int? // how many old ones the person agreed to lose

        var time: String { (hour < 10 ? "0" : "") + "\(hour):00" }
        static let weekdays = [-1, 1, 2, 3, 4, 5, 6, 0]
        static func often(_ weekday: Int) -> String {
            switch weekday {
            case 0: tr("Chủ nhật hằng tuần")
            case 1: tr("Thứ hai hằng tuần")
            case 2: tr("Thứ ba hằng tuần")
            case 3: tr("Thứ tư hằng tuần")
            case 4: tr("Thứ năm hằng tuần")
            case 5: tr("Thứ sáu hằng tuần")
            case 6: tr("Thứ bảy hằng tuần")
            default: tr("Hằng ngày")
            }
        }
        var words: String { on ? tr("Tự sao lưu: \(Self.often(weekday)), \(time). Giữ \(String(keep)) bản gần nhất.") : tr("Tự sao lưu đang tắt. Máy chủ chỉ sao lưu khi bạn bấm, và trước mỗi lần cập nhật hoặc khôi phục.") }
    }
}

private struct PlanForm: View {
    let api: API
    var kept: Int // of those that count
    @State var plan: Backups.Plan
    var done: () async -> Void
    @State private var original: Backups.Plan?
    @State private var asking = false
    @State private var busy = false
    @State private var error: Error?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let gone = max(0, kept - plan.keep)
        SoftForm {
            Section {
                Toggle("Tự sao lưu", isOn: $plan.on)
                Picker("Bao lâu một lần", selection: $plan.weekday) { ForEach(Backups.Plan.weekdays, id: \.self) { Text(Backups.Plan.often($0)).tag($0) } }
                Picker("Lúc mấy giờ", selection: $plan.hour) { ForEach(0 ..< 24, id: \.self) { Text(verbatim: ($0 < 10 ? "0" : "") + "\($0):00").tag($0) } }
            } footer: { Text("Theo giờ của máy chủ.") }
            Section {
                Picker("Giữ lại bao nhiêu bản", selection: $plan.keep) { ForEach(Set([3, 7, 14, 30, 60, 90, plan.keep]).sorted(), id: \.self) { Text("\($0) bản gần nhất").tag($0) } }
                if gone > 0 { Label("Khi lưu, \(String(gone)) bản cũ nhất trên máy chủ sẽ bị xoá.", systemImage: "exclamationmark.triangle") }
            } footer: { Text("Tính cả bản do bạn bấm Sao lưu ngay.") }
            Section { GoButton(title: "Lưu", busy: busy) { if gone > 0 { asking = true } else { save(0) } }.disabled(busy) }
        }
        .navigationTitle("Lịch sao lưu").navigationBarTitleDisplayMode(.inline)
        .keepsTyped(original != nil && plan != original)
        .onAppear { original = original ?? plan }
        .confirmationDialog("Xoá \(String(gone)) bản sao lưu cũ nhất?", isPresented: $asking, titleVisibility: .visible) { Button("Xoá và lưu", role: .destructive) { save(gone) } } message: {
            Text("Máy chủ chỉ còn giữ \(String(plan.keep)) bản gần nhất. Các bản bị xoá không lấy lại được.")
        }
        .errorAlert($error)
    }

    private func save(_ gone: Int) {
        busy = true
        Task {
            defer { busy = false }
            var next = plan
            next.remove = gone
            do {
                try await api.perform("PUT", "/api/backups/plan", next)
                original = plan
                await done()
                dismiss()
            } catch { self.error = error }
        }
    }
}

struct BackupView: View {
    let api: API
    @State private var now: Backups?
    @State private var restoring: Restoring?
    @State private var busy = false
    @State private var error: Error?

    fileprivate struct Restoring: Identifiable {
        var saved: Backups.Saved? // nil for a file
        var id: String { saved?.name ?? "" }
    }

    var body: some View {
        SoftForm {
            if let now {
                Section {
                    if now.failed { Label("Lần tự sao lưu gần nhất không xong. Có thể ổ đĩa của máy chủ đã đầy.", systemImage: "exclamationmark.triangle") }
                    if now.possible, now.backups.isEmpty { Text("Chưa có bản nào.").foregroundStyle(Color.muted) }
                    ForEach(now.backups.prefix(7)) { row($0) }
                    if now.backups.count > 7 { DisclosureGroup("Các bản cũ hơn (\(now.backups.count - 7))") { VStack { ForEach(now.backups.dropFirst(7)) { row($0) } } } }
                    if now.possible {
                        Button { make() } label: {
                            HStack {
                                Label("Sao lưu ngay", systemImage: "externaldrive.badge.plus")
                                if busy { ProgressView().accessibilityLabel("Đang sao lưu") }
                            }
                        }
                        .disabled(busy)
                        if let plan = now.plan {
                            NavigationLink("Đổi lịch và số bản giữ lại") { PlanForm(api: api, kept: now.backups.count { $0.kind == "night" }, plan: plan) { await load() } }
                        }
                    }
                } header: { Text("Bản sao lưu trên máy chủ") } footer: {
                    if !now.possible { Text("Máy chủ này chưa có chỗ để tự sao lưu. Hãy tải một bản về máy ở dưới.") } else if let plan = now.plan { Text(plan.words) }
                }
                Section {
                    NavigationLink("Bản sao lưu trên cloud") { CloudsView(api: api) }
                } footer: { Text("Máy chủ hỏng hẳn vẫn khôi phục được. Cần nhớ mật khẩu của bản sao.") }
                Section {
                    NavigationLink("Tải bản sao lưu về máy") { DownloadBackup(api: api, askCode: now.askCode) }
                    Button("Khôi phục từ file") { restoring = Restoring() }
                } header: { Text("File sao lưu") } footer: {
                    Text("Bản trên máy chủ mất theo khi ổ đĩa hỏng. Nếu không dùng cloud, hãy tải một bản về máy khác sau mỗi lần thay đổi lớn. File dùng được cả khi chuyển sang máy chủ mới.")
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Sao lưu").navigationBarTitleDisplayMode(.inline).tip("backup")
        .refreshable { await load() }
        .sheet(item: $restoring) { RestoreForm(api: api, saved: $0.saved, askCode: now?.askCode == true) }
        .errorAlert($error)
        .task { await load() }
    }

    private func row(_ saved: Backups.Saved) -> some View {
        HStack {
            VStack(alignment: .leading) {
                Text(Date(timeIntervalSince1970: TimeInterval(saved.at)).formatted(date: .abbreviated, time: .shortened))
                Text(verbatim: "\(saved.kind == "undo" ? tr("Trước khi khôi phục hoặc cập nhật") : tr("Sao lưu")), \(Int64(saved.size).formatted(.byteCount(style: .file)))").font(.subheadline).foregroundStyle(Color.muted)
            }
            Spacer()
            Button("Khôi phục") { restoring = Restoring(saved: saved) }.buttonStyle(.borderless).frame(minHeight: 44).accessibilityLabel("Khôi phục bản \(when(saved.at))")
        }
    }

    private func load() async {
        do { now = try await api.get("/api/backups") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func make() {
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform("POST", "/api/backups") } catch { self.error = error }
            await load()
        }
    }
}

/// All data leaves here, or is replaced, so the server asks who is there.
struct CodeField: View {
    @Binding var code: String

    var body: some View { TextField("Mã 6 số trong ứng dụng xác thực", text: $code).keyboardType(.numberPad).textContentType(.oneTimeCode).frame(minHeight: 34) }
}

private struct DownloadBackup: View {
    let api: API
    let askCode: Bool
    @State private var password = ""
    @State private var again = ""
    @State private var code = ""
    @State private var file: URL?
    @State private var saving = false
    @State private var saved = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section {
                SecureField("Đặt mật khẩu cho file", text: $password).textContentType(.newPassword).frame(minHeight: 34)
                SecureField("Nhập lại mật khẩu", text: $again).textContentType(.newPassword).frame(minHeight: 34)
                if askCode { CodeField(code: $code) }
                GoButton(title: "Tải bản sao lưu", busy: busy, action: get).disabled(busy || password.count < 10 || again.isEmpty || askCode && code.isEmpty)
                if saved { Label("Đã tải bản sao lưu", systemImage: "checkmark.circle.fill") }
            } footer: { Text("Ít nhất 10 ký tự. Quên mật khẩu này thì không mở lại được file.") }
        }
        .navigationTitle("Tải bản sao lưu về máy").navigationBarTitleDisplayMode(.inline)
        .fileMover(isPresented: $saving, file: file) { result in
            switch result {
            case .success: (saved, password, again, code) = (true, "", "", "")
            case let .failure(failure): error = failure
            }
            clear()
        } onCancellation: { clear() }
        .errorAlert($error)
    }

    private func get() {
        guard password == again else { return error = APIError(code: "password", message: tr("Hai mật khẩu chưa giống nhau.")) }
        (busy, saved) = (true, false)
        hideKeyboard()
        Task {
            defer { busy = false }
            do {
                let data = try await api.data("POST", "/api/backups/download", JSONEncoder().encode(["password": password, "code": code]))
                let to = FileManager.default.temporaryDirectory.appending(path: "buddy-vision-\(Date().formatted(.iso8601.year().month().day())).bvbackup")
                try data.write(to: to, options: [.atomic, .completeFileProtection])
                (file, saving) = (to, true)
            } catch { self.error = error }
        }
    }

    private func clear() {
        if let file { try? FileManager.default.removeItem(at: file) } // still there when nobody wanted it
        file = nil
    }
}

struct RestoreForm: View {
    let api: API
    let saved: Backups.Saved? // nil for a file, here or in a cloud
    var cloud: (kind: String, file: Clouds.File, known: Bool)?
    let askCode: Bool
    @Environment(Session.self) private var session
    @State private var file: (name: String, data: Data)?
    @State private var password = ""
    @State private var code = ""
    @State private var picking = false
    @State private var sure = false
    @State private var busy = false
    @State private var error: Error?

    private var missing: Bool { (cloud.map { !$0.known && password.isEmpty } ?? (saved == nil && (file == nil || password.isEmpty))) || askCode && code.isEmpty }

    var body: some View {
        NavigationStack {
            SoftForm {
                if let cloud {
                    Section { SecureField("Mật khẩu của bản sao", text: $password).frame(minHeight: 34) } footer: { if cloud.known { Text("Để trống nếu bản này dùng mật khẩu hiện tại.") } }
                } else if saved == nil {
                    Section {
                        Button(file?.name ?? tr("Chọn file sao lưu"), systemImage: "doc") { picking = true }
                        SecureField("Mật khẩu của file", text: $password).frame(minHeight: 34)
                    }
                }
                Section {
                    Text("Camera, người dùng, khu vực, bản đồ và mọi cài đặt hiện tại được thay bằng dữ liệu trong bản sao lưu. Ảnh của các sự kiện cũ và số liệu giám sát sẽ mất. Máy chủ khởi động lại, camera mất hình khoảng một phút và mọi người phải đăng nhập lại.")
                    if askCode { CodeField(code: $code) }
                    Toggle("Tôi đồng ý thay toàn bộ dữ liệu hiện tại", isOn: $sure)
                    GoButton(title: "Khôi phục", busy: busy, role: .destructive, action: restore).disabled(!sure || busy || missing)
                }
            }
            .navigationTitle((saved?.at ?? cloud?.file.at).map { Text("Quay về \(when($0))?") } ?? Text("Khôi phục từ file")).navigationBarTitleDisplayMode(.inline)
            .cancels(file != nil || !password.isEmpty || sure, busy: busy)
            .fileImporter(isPresented: $picking, allowedContentTypes: [.data]) { picked in
                do {
                    let url = try picked.get(), open = url.startAccessingSecurityScopedResource()
                    defer { if open { url.stopAccessingSecurityScopedResource() } }
                    file = (url.lastPathComponent, try Data(contentsOf: url))
                } catch { self.error = error }
            }
            .errorAlert($error)
        }
    }

    private func restore() {
        busy = true
        hideKeyboard()
        Task {
            defer { busy = false }
            do {
                if let saved { try await api.perform("POST", "/api/backups/saved/\(saved.name)/restore", ["code": code]) } else if let cloud {
                    try await api.perform("POST", "/api/backups/clouds/\(cloud.kind)/restore", ["file": cloud.file.id, "password": password, "code": code])
                } else if let file {
                    _ = try await api.data("POST", "/api/backups/restore", API.form(["code": code, "password": password], file: file.data))
                }
                await Session.closeEverything()
                session.restored()
            } catch { self.error = error }
        }
    }
}

// MARK: - Signing in with Google and Microsoft

nonisolated struct SignInWay: Codable, Identifiable {
    var id, name: String
    var source: String // "app": entered here, "server": in the server's configuration, "": none
    var clientId, tenant: String
    var redirect: String // to paste at Google or Microsoft
    var spare: Bool // the server's configuration has one too

    var state: String { source == "app" ? tr("Đang dùng") : source.isEmpty ? tr("Chưa thiết lập") : tr("Đang dùng, đặt trong cấu hình máy chủ") }
}

struct SignInsView: View {
    let api: API
    @State private var ways: [SignInWay]?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let ways {
                Section {
                    ForEach(ways) { way in
                        NavigationLink { SignInForm(api: api, way: way) } label: { Label { Text(verbatim: way.name); Text(way.state) } icon: { Image(systemName: "person.badge.key") } }
                    }
                } footer: { Text("Các nút ở màn hình đăng nhập. Chỉ người bạn đã thêm vào nhà mới vào được, dù bật cách nào.") }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle(.signIns).navigationBarTitleDisplayMode(.inline).tip("signin")
        .errorAlert($error)
        .onAppear { Task { await load() } } // also on the way back
    }

    private func load() async {
        do { ways = try await api.get("/api/signin") } catch where !error.isCancellation { self.error = error } catch {}
    }
}

private struct SignInForm: View {
    let api: API
    @State var way: SignInWay
    @State private var id = ""
    @State private var tenant = ""
    @State private var secret = ""
    @State private var busy = false
    @State private var saved = false
    @State private var removing = false
    @State private var error: Error?
    @Environment(\.webAuthenticationSession) private var browser

    private var google: Bool { way.id == "google" }

    var body: some View {
        SoftForm {
            Section {
                LabeledContent("Trạng thái", value: way.state)
                if saved { Label("Đăng nhập thử thành công. Đã lưu.", systemImage: "checkmark.circle.fill") }
                if way.source == "app" { Button("Gỡ", role: .destructive) { removing = true }.disabled(busy).removes().accessibilityLabel("Gỡ \(way.name)") }
            }
            Section {
                Text("Địa chỉ cần dán vào trang đó (redirect URI):")
                Text(verbatim: way.redirect).font(.subheadline.monospaced()).textSelection(.enabled)
                CopyButton(title: "Sao chép địa chỉ", text: way.redirect)
                Link(google ? "Mở trang của Google" : "Mở trang của Microsoft", destination: URL(string: google ? "https://console.cloud.google.com/auth/clients" : "https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade")!)
                Steps(list: google ? [tr("Bấm Create client, chọn loại Web application. Lần đầu, Google hỏi thêm tên app và email của bạn."), tr("Dán địa chỉ ở trên vào Authorized redirect URIs, rồi bấm Create."), tr("Sao chép Client ID và Client secret vào đây.")]
                    : [tr("Bấm New registration. Ở Redirect URI, chọn Web rồi dán địa chỉ ở trên."), tr("Ở trang Overview, sao chép Application (client) ID và Directory (tenant) ID vào đây."), tr("Vào Certificates & secrets, bấm New client secret, rồi sao chép cột Value.")]).font(.subheadline)
            } header: { Text(way.source.isEmpty ? "Thiết lập" : "Đổi") }
            Section {
                field(google ? "Client ID" : "Application (client) ID", $id)
                if !google { field("Directory (tenant) ID", $tenant) }
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: "Client secret").font(.subheadline).foregroundStyle(Color.muted).accessibilityHidden(true)
                    SecureField(text: $secret, prompt: way.source.isEmpty ? nil : Text("Để trống nếu không đổi.")) { Text(verbatim: "Client secret") }.frame(minHeight: 30)
                }
                GoButton(title: "Đăng nhập thử và lưu", busy: busy, action: attempt).disabled(busy || id.isEmpty || !google && tenant.isEmpty || way.source.isEmpty && secret.isEmpty)
            } footer: { Text("Trang \(way.name) mở ra để bạn đăng nhập thử. Cài đặt chỉ được lưu khi đăng nhập thử thành công, nên không ai bị khoá ngoài.") }
        }
        .navigationTitle(way.name).navigationBarTitleDisplayMode(.inline)
        .keepsTyped(id != way.clientId || tenant != way.tenant || !secret.isEmpty)
        .onAppear { if id.isEmpty { (id, tenant) = (way.clientId, way.tenant) } }
        .confirmationDialog(Text(way.spare ? "Gỡ cài đặt \(way.name) đã lưu ở đây?" : "Gỡ đăng nhập bằng \(way.name)?"), isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ", role: .destructive) { run { try await api.perform("DELETE", "/api/signin/\(way.id)") } }
        } message: { Text(way.spare ? "Máy chủ dùng lại cài đặt trong cấu hình của nó." : "Người đang dùng cách này không đăng nhập lại được.") }
        .errorAlert($error)
    }

    private func field(_ title: String, _ text: Binding<String>) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: title).font(.subheadline).foregroundStyle(Color.muted).accessibilityHidden(true)
            TextField(text: text) { Text(verbatim: title) }.textInputAutocapitalization(.never).autocorrectionDisabled().frame(minHeight: 30)
        }
    }

    /// The server saves these settings only once somebody has really signed in with them.
    private func attempt() {
        run {
            let page: [String: String] = try await api.send("POST", "/api/signin/\(way.id)/try", ["clientId": id, "secret": secret, "tenant": google ? "" : tenant])
            if api.demo == nil {
                guard let url = URL(string: "\(page["url"] ?? "")&lang=\(appLanguage)", relativeTo: api.base) else { throw URLError(.badURL) }
                let back = try await browser.authenticate(using: url.absoluteURL, callbackURLScheme: "buddyvision", preferredBrowserSession: nil)
                guard URLComponents(url: back, resolvingAgainstBaseURL: false)?.queryItems?.contains(where: { $0.name == "saved" && $0.value == way.id }) == true else {
                    throw APIError(code: "sign_in", message: tr("Đăng nhập không thành công. Hãy thử lại."))
                }
            }
            saved = true
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        (busy, saved) = (true, false)
        hideKeyboard()
        Task {
            defer { busy = false }
            do {
                try await work()
                let fresh: [SignInWay] = try await api.get("/api/signin")
                if let same = fresh.first(where: { $0.id == way.id }) { (way, id, tenant, secret) = (same, same.clientId, same.tenant, "") }
            } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin {} catch { self.error = error }
        }
    }
}

// MARK: - What went wrong

nonisolated struct Problems: Codable {
    nonisolated struct Problem: Codable {
        var level, message: String
        var details, reason: String?
        var count, last: Int
    }

    var since: Int
    var problems: [Problem]
}

struct ProblemsView: View {
    let api: API
    @State private var now: Problems?
    @State private var report = ""
    @State private var names: [String: String] = [:]
    @State private var error: Error?

    var body: some View {
        SoftList {
            if let now {
                Section {
                    if now.problems.isEmpty { Label("Chưa có lỗi nào.", systemImage: "checkmark.circle") }
                    let copy = CopyButton(title: "Sao chép để gửi đi", text: report)
                    if now.problems.isEmpty { copy } else { copy.prominent() }
                } footer: { Text("Bản sao chép đã che mật khẩu, địa chỉ, tên người và tên camera.") }
                if !now.problems.isEmpty {
                    Section {
                        ForEach(now.problems.indices, id: \.self) { i in
                            let problem = now.problems[i], more = [named(problem.details), problem.reason ?? ""].filter { !$0.isEmpty }.joined(separator: ". ")
                            Label {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(verbatim: problem.message).fontWeight(.semibold)
                                    if !more.isEmpty { Text(verbatim: more).font(.subheadline) }
                                    Text(problem.count > 1 ? tr("\(problem.count) lần, gần nhất \(when(problem.last))") : when(problem.last)).font(.subheadline).foregroundStyle(Color.muted)
                                }
                            } icon: { Image(systemName: problem.level == "ERROR" ? "exclamationmark.triangle" : "questionmark.circle") }
                            .accessibilityElement(children: .combine)
                        }
                    } footer: { Text("Lỗi và cảnh báo từ khi máy chủ khởi động, \(when(now.since)). Lỗi giống nhau được gộp lại. Nội dung bằng tiếng Anh, dành cho người sửa app.") }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Nhật ký lỗi").navigationBarTitleDisplayMode(.inline).tip("problems")
        .refreshable { await load() }
        .errorAlert($error)
        .task { await load() }
    }

    /// The name of the camera only on this screen; the copy keeps the id.
    private func named(_ details: String?) -> String {
        (details ?? "").replacing(#/camera=(\S+)/#) { found in names[String(found.1)].map { tr("camera \($0)") } ?? String(found.0) }
    }

    private func load() async {
        do {
            let raw = try await api.data("GET", "/api/problems")
            let fresh = try JSONDecoder().decode(Problems.self, from: raw)
            let server = ((try JSONSerialization.jsonObject(with: raw) as? [String: Any])?["server"]).flatMap { try? JSONSerialization.data(withJSONObject: $0, options: .sortedKeys) } ?? Data()
            let lines = fresh.problems.map { "\(Self.time($0.last)) x\($0.count) \($0.level) " + [$0.message, $0.details ?? "", $0.reason ?? ""].filter { !$0.isEmpty }.joined(separator: " | ") }
            report = (["Buddy Vision, \(Date().formatted(.iso8601))", String(decoding: server, as: UTF8.self)] + lines).joined(separator: "\n")
            now = fresh
            let cameras: [Camera] = (try? await api.get("/api/cameras")) ?? []
            names = Dictionary(cameras.map { ($0.id, $0.name) }) { $1 }
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private static func time(_ at: Int) -> String { Date(timeIntervalSince1970: TimeInterval(at)).formatted(.iso8601) }
}
