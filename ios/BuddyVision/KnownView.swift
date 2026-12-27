import SwiftUI

private let privacy = tr("Người chỉ được so bằng quần áo, dáng người và đồ mang theo trong khoảng 18 giờ gần nhất. Dịch vụ AI không so khuôn mặt. AI có thể nhầm, nên tên luôn chờ bạn xác nhận.")

/// The people, vehicles, pets and things this household knows by name.
struct KnownView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var known: [Subject]?
    @State private var editing: Subject?
    @State private var removing: Subject?
    @State private var facing: Subject?
    @State private var error: Error?

    var body: some View {
        PeopleList(api: api, names: known?.map(\.name)) { await load() } rest: {
            ForEach(Subject.kinds, id: \.self) { kind in
                let list = (known ?? []).filter { $0.kind == kind }
                if !list.isEmpty { Section(Subject.label(kind)) { ForEach(list) { row($0) } } }
            }
            Section {
                if session.role != .viewer { Button("Thêm người hoặc đồ vật", systemImage: "plus") { editing = Subject(kind: "person") } }
            } footer: {
                VStack(alignment: .leading, spacing: 8) {
                    if session.role == .admin, !session.ai.isEmpty, session.user?.aiAllowed != true { Text("Bạn chưa cho phép gửi hình, nên AI chỉ gợi ý tên khi một quản trị viên khác đã cho phép.") }
                    Text(privacy)
                }
            }
        }
        .overlay { if known == nil { LoadingOrRetry { await load() } } }
        .navigationTitle("Người và vật quen").tip("names")
        .navigationBarTitleDisplayMode(.inline)
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { SubjectForm(api: api, kinds: Subject.kinds, subject: $0) { _ in } }
        .sheet(item: $facing) { HouseholdFace(api: api, subject: $0) { await load() } }
        .confirmationDialog("Xoá \(removing?.name ?? "")? Tên này và ảnh mẫu cũng bị xoá khỏi mọi sự kiện.", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { subject in
            Button("Xoá", role: .destructive) {
                Task {
                    do { try await api.perform("DELETE", "/api/subjects/\(subject.id)") } catch { self.error = error }
                    await load()
                }
            }
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func row(_ subject: Subject) -> some View {
        HStack {
            Image(systemName: Subject.symbol(subject.kind)).foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(subject.name).font(.headline)
                if !subject.note.isEmpty { Text(subject.note).font(.subheadline).foregroundStyle(Color.muted) }
                Text(detail(subject)).font(.subheadline).foregroundStyle(Color.muted)
                if subject.kind == "person", let faces = subject.faces { Text(faces > 0 ? "Đã nhớ khuôn mặt" : "Chưa nhớ khuôn mặt, nên chỉ nhận ra trong ngày").font(.subheadline).foregroundStyle(Color.muted) }
            }
            Spacer()
            if session.role != .viewer {
                Menu {
                    Button("Sửa", systemImage: "pencil") { editing = subject }
                    if subject.kind == "person" { Button("Khuôn mặt", systemImage: "faceid") { facing = subject } }
                    if session.role == .admin { Button("Xoá", systemImage: "trash", role: .destructive) { removing = subject } }
                } label: {
                    Label("Tuỳ chọn cho \(subject.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                }
            }
        }
    }

    private func detail(_ subject: Subject) -> String {
        let seen = subject.seen == 0 ? tr("Chưa gán vào sự kiện nào")
            : tr("Thấy \(Date(timeIntervalSince1970: TimeInterval(subject.seen)).formatted(.relative(presentation: .named))), \(subject.samples) ảnh mẫu")
        return seen + (subject.auto ? tr(", AI gợi ý tên") : "")
    }

    private func load() async {
        do { known = try await api.get("/api/subjects") } catch where !error.isCancellation { self.error = error } catch {}
    }
}

struct SubjectForm: View {
    let api: API
    var kinds: [String]
    @State var subject: Subject
    var onSave: (Subject) async throws -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var original: Subject?
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    LabeledContent("Tên") { TextField(example, text: $subject.name).multilineTextAlignment(.trailing) }
                    if subject.id == 0, kinds.count > 1 {
                        Picker("Loại", selection: $subject.kind) { ForEach(kinds, id: \.self) { Text(Subject.label($0)).tag($0) } }
                    }
                    TextField(subject.kind == "vehicle" ? "Mô tả, ví dụ biển số và màu xe" : "Mô tả, không bắt buộc", text: $subject.note, axis: .vertical)
                }
                Section {
                    Toggle("Để AI gợi ý tên", isOn: $subject.auto)
                } footer: {
                    Text(tr("Khi có sự kiện mới, ảnh và một ảnh mẫu được gửi tới dịch vụ AI để so. ") + privacy)
                }
            }
            .navigationTitle(subject.id == 0 ? "Thêm tên mới" : "Sửa \(subject.name)")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    SaveButton(busy: busy, action: save).disabled(subject.name.trimmingCharacters(in: .whitespaces).isEmpty)
                }
            }
            .cancels(original != nil && subject != original, busy: busy)
            .onAppear { original = original ?? subject }
            .errorAlert($error)
        }
    }

    private var example: String {
        switch subject.kind {
        case "person": "Ba"
        case "vehicle": tr("Xe nhà")
        case "pet": tr("Mực")
        default: tr("Thùng hàng")
        }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                let saved: Subject = try await api.send(subject.id == 0 ? "POST" : "PUT", subject.id == 0 ? "/api/subjects" : "/api/subjects/\(subject.id)", subject)
                subject.id = saved.id // a second try after a failed onSave must not add it again
                try await onSave(saved)
                dismiss()
            } catch { self.error = error }
        }
    }
}

/// Who or what an event shows: names people gave, the AI's guess to confirm, and a way to add a name.
struct EventNames: View {
    let api: API
    @Binding var event: CameraEvent
    @Environment(Session.self) private var session
    @State private var naming = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        let labels = event.labels ?? [], mayName = session.role != .viewer
        VStack(alignment: .leading, spacing: 10) {
            ForEach(labels, id: \.self) { label in
                let name = Label(label.guess ? tr("Có thể là \(label.name)") : label.name, systemImage: Subject.symbol(label.kind)).font(.headline)
                ViewThatFits(in: .horizontal) { // a long name takes its own line
                    HStack { name; Spacer(); if mayName { answers(label) } }
                    VStack(alignment: .leading, spacing: 12) { name; if mayName { HStack { answers(label, wide: true) } } }
                }
                .frame(minHeight: 44)
            }
            if mayName, event.picture == true {
                Button { naming = true } label: {
                    Label(labels.isEmpty ? "Đặt tên cho \(event.labelKinds.count == 1 ? Subject.label(event.labelKinds[0]).lowercased() : tr("điều này"))" : "Thêm tên khác", systemImage: "tag")
                        .frame(maxWidth: .infinity, minHeight: 34)
                }
                .buttonStyle(.bordered)
            }
        }
        .disabled(busy)
        .sheet(isPresented: $naming) { NamePicker(api: api, event: event) { add($0) } }
        .errorAlert($error)
    }

    @ViewBuilder
    private func answers(_ label: EventLabel, wide: Bool = false) -> some View {
        let width: CGFloat? = wide ? .infinity : nil
        if label.guess {
            Button { set(label, true) } label: { Text("Đúng").frame(maxWidth: width, minHeight: 30) }.prominent()
            Button { set(label, false) } label: { Text("Không phải").frame(maxWidth: width, minHeight: 30) }.buttonStyle(.bordered).tint(.primary)
        } else {
            Button { set(label, false) } label: { Text("Bỏ tên").frame(maxWidth: width, minHeight: 30) }.buttonStyle(.bordered).tint(.primary).accessibilityLabel("Bỏ tên \(label.name)")
        }
    }

    private func set(_ label: EventLabel, _ on: Bool) {
        let id = event.id
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform(on ? "PUT" : "DELETE", "/api/events/\(id)/labels/\(label.subjectId)")
                guard event.id == id else { return }
                event.labels?.removeAll { $0.subjectId == label.subjectId }
                if on { add(Subject(id: label.subjectId, kind: label.kind, name: label.name)) }
            } catch { self.error = error }
        }
    }

    private func add(_ subject: Subject) {
        event.labels = (event.labels ?? []).filter { $0.subjectId != subject.id } + [EventLabel(subjectId: subject.id, name: subject.name, kind: subject.kind, guess: false)]
    }
}

private struct NamePicker: View {
    let api: API
    var event: CameraEvent
    var onPick: (Subject) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var known: [Subject]?
    @State private var adding: Subject?
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftList {
                Section {
                    ForEach(known ?? []) { subject in
                        Button {
                            Task { do { try await pick(subject) } catch { self.error = error } }
                        } label: { Label(subject.name, systemImage: Subject.symbol(subject.kind)).frame(minHeight: 34) }
                    }
                    if known == nil { ProgressView() }
                    Button("Thêm tên mới", systemImage: "plus") { adding = Subject(kind: event.labelKinds[0]) }
                } footer: {
                    Text(tr("Ảnh này được giữ làm ảnh mẫu cho tên bạn chọn. ") + privacy)
                }
            }
            .navigationTitle("Trong ảnh là")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } } }
            .sheet(item: $adding) { SubjectForm(api: api, kinds: event.labelKinds, subject: $0) { try await pick($0) } }
            .task {
                do {
                    let all: [Subject] = try await api.get("/api/subjects")
                    known = all.filter { event.labelKinds.contains($0.kind) }
                } catch where !error.isCancellation { self.error = error } catch {}
            }
            .errorAlert($error)
        }
        .presentationDetents([.medium, .large])
    }

    private func pick(_ subject: Subject) async throws {
        try await api.perform("PUT", "/api/events/\(event.id)/labels/\(subject.id)")
        onPick(subject)
        dismiss()
    }
}
