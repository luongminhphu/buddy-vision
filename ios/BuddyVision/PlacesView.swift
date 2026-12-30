import SwiftUI

/// Chooses a place from the whole tree. 0 is no place.
struct PlacePicker: View {
    var title: String
    var none: String
    var places: [Place]
    @Binding var selection: Int

    var body: some View {
        Picker(title, selection: $selection) {
            Text(none).tag(0)
            ForEach(places.tree, id: \.0.id) { place, _ in Text(places.path(place.id)).tag(place.id) }
        }
    }
}

/// Changes one or many cameras at once: where they are, or whether they are indoors.
/// When something stops with it, or other people see more or less, the server says what, and the person is asked first.
struct Sorts: ViewModifier {
    enum Change: Equatable { case places([String: Int]), environments([String: String]) }

    let api: API
    @Binding var asked: Change?
    var done: () async -> Void
    @State private var doubt: (change: Change, message: String)?
    @State private var error: Error?

    nonisolated struct Order<Value: Codable>: Codable {
        var cameras: [String: Value]
        var confirmed: Bool
    }

    func body(content: Content) -> some View {
        let moving = if case .places = doubt?.change { true } else { false }
        content
            .onChange(of: asked) {
                guard let change = asked else { return }
                asked = nil
                save(change, false)
            }
            .alert(moving ? "Đổi người xem được camera?" : "Xếp vào trong nhà?", isPresented: Binding(get: { doubt != nil }, set: { if !$0 { doubt = nil } }), presenting: doubt) { doubt in
                Button(moving ? "Chuyển" : "Xếp vào trong nhà", role: .destructive) { save(doubt.change, true) }
                Button("Huỷ", role: .cancel) {}
            } message: { Text($0.message) }
            .errorAlert($error)
    }

    private func save(_ change: Change, _ confirmed: Bool) {
        Task {
            do {
                switch change {
                case .places(let cameras): try await api.perform("PUT", "/api/cameras/places", Order(cameras: cameras, confirmed: confirmed))
                case .environments(let cameras): try await api.perform("PUT", "/api/cameras/environments", Order(cameras: cameras, confirmed: confirmed))
                }
            } catch let error as APIError where ["stops", "access"].contains(error.code) {
                return doubt = (change, error.message)
            } catch { self.error = error }
            await done()
        }
    }
}

/// The tree of sites, buildings, floors and rooms, and which camera is where.
struct PlacesView: View {
    let api: API
    @State private var places: [Place]?
    @State private var cameras: [Camera] = []
    @State private var editing: Place?
    @State private var removing: Place?
    @State private var sorting: Sorts.Change?
    @State private var chosen: Set<String> = [] // cameras
    @State private var target = -1 // the area to move them to
    @State private var error: Error?

    var body: some View {
        SoftList {
            Section {
                if let places {
                    ForEach(places.tree, id: \.0.id) { place, depth in row(place, depth) }
                    Button("Thêm khu vực", systemImage: "plus") { editing = Place(kind: places.isEmpty ? "building" : "room") }
                } else {
                    LoadingOrRetry { await load() }
                }
            }
            if let places, !cameras.isEmpty { several(places) }
        }
        .navigationTitle("Khu vực").tip("areas")
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { PlaceForm(api: api, places: places ?? [], place: $0) }
        .confirmationDialog("Xoá \(removing?.name ?? "")?",
                            isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { place in
            Button("Xoá khu vực", role: .destructive) { run { try await api.perform("DELETE", "/api/places/\(place.id)") } }
        } message: { _ in Text("Khu vực và camera bên trong được chuyển lên cấp trên. Người chỉ được xem khu vực này sẽ mất quyền xem camera của nó.") }
        .modifier(Sorts(api: api, asked: $sorting) { await load() })
        .task { await load() }
        .errorAlert($error)
    }

    /// Every ticked camera gets the same area or type. The ticks stay, so both can be set in turn.
    private func several(_ places: [Place]) -> some View {
        let all = Set(cameras.map(\.id)), picked = chosen.intersection(all)
        let hints = cameras.filter { $0.environment == "" && $0.environmentGuess?.isEmpty == false }
        return Section {
            tick(tr("Chọn tất cả"), picked == all) { chosen = picked == all ? [] : all }.bold()
            ForEach(cameras) { camera in
                tick(camera.name, detail: detail(camera, places), picked.contains(camera.id)) { if chosen.remove(camera.id) == nil { chosen.insert(camera.id) } }
            }
            Text(picked.isEmpty ? "Chọn một hay nhiều camera, rồi đặt một lần." : "Đã chọn \(picked.count) camera").foregroundStyle(Color.muted)
            if !places.isEmpty {
                Picker("Khu vực", selection: $target) {
                    Text("Chọn khu vực").tag(-1)
                    ForEach(places.tree, id: \.0.id) { place, _ in Text(places.path(place.id)).tag(place.id) }
                    Text("Chưa xếp khu vực").tag(0)
                }
                GoButton(title: "Chuyển", busy: false) { sorting = .places(Dictionary(uniqueKeysWithValues: picked.map { ($0, target) })) }.disabled(picked.isEmpty || target < 0 || target > 0 && !places.contains { $0.id == target })
            }
            HStack {
                ForEach(["indoor", "outdoor"], id: \.self) { to in
                    Button { sorting = .environments(Dictionary(uniqueKeysWithValues: picked.map { ($0, to) })) } label: { Text(Camera.label(to)).frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered).tint(.primary)
                }
            }
            .disabled(picked.isEmpty)
            if !hints.isEmpty {
                Button("Dùng gợi ý cho \(hints.count) camera", systemImage: "checkmark") { sorting = .environments(Dictionary(uniqueKeysWithValues: hints.map { ($0.id, $0.environmentGuess ?? "") })) }
            }
        } header: { TipHeader("Đặt cho nhiều camera", "environment") } footer: {
            Text("Camera trong nhà không hiện phần nắng mưa. Ban công, sân, cổng là ngoài trời.")
        }
    }

    private func tick(_ title: String, detail: String? = nil, _ on: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 12) {
                Image(systemName: on ? "checkmark.circle.fill" : "circle").font(.title3).foregroundStyle(on ? AnyShapeStyle(.tint) : AnyShapeStyle(Color.muted)).accessibilityHidden(true)
                VStack(alignment: .leading) {
                    Text(title)
                    if let detail { Text(detail).font(.subheadline).foregroundStyle(Color.muted) }
                }
                Spacer()
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain).accessibilityAddTraits(on ? .isSelected : [])
    }

    private func detail(_ camera: Camera, _ places: [Place]) -> String {
        let place = places.first { $0.id == camera.placeId }?.name ?? (places.isEmpty ? nil : tr("Chưa xếp khu vực")), guess = camera.environmentGuess ?? ""
        let type = camera.environment.map { !$0.isEmpty ? Camera.label($0) : guess == "indoor" ? tr("Có vẻ trong nhà") : guess == "outdoor" ? tr("Có vẻ ngoài trời") : tr("Chưa rõ trong hay ngoài") }
        return [place, type].compactMap(\.self).joined(separator: ", ")
    }

    private func row(_ place: Place, _ depth: Int) -> some View {
        HStack {
            Image(systemName: Place.symbol(place.kind)).foregroundStyle(.tint).frame(width: 28).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(place.name).font(.headline)
                let count = cameras.filter { places?.inside(place.id).contains($0.placeId ?? 0) == true }.count
                Text(Place.label(place.kind) + (count > 0 ? ", \(count) camera" : "")).font(.subheadline).foregroundStyle(Color.muted)
                if !place.address.isEmpty { Text(place.address).font(.subheadline).foregroundStyle(Color.muted) }
            }
            Spacer()
            Menu {
                if Place.rank(place.kind) < 4 {
                    Button("Thêm bên trong", systemImage: "plus") {
                        editing = Place(parentId: place.id, kind: Place.kinds.first { Place.rank($0) > Place.rank(place.kind) } ?? "room")
                    }
                }
                Button("Sửa", systemImage: "pencil") { editing = place }
                Button("Xoá", systemImage: "trash", role: .destructive) { removing = place }
            } label: {
                Label("Tuỳ chọn cho \(place.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
            }
        }
        .padding(.leading, CGFloat(depth) * 20)
        .accessibilityElement(children: .contain)
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            places = try await api.get("/api/places")
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}

private struct PlaceForm: View {
    let api: API
    let places: [Place]
    @State var place: Place
    @State private var original: Place?
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var error: Error?

    private var parents: [Place] {
        let own = places.inside(place.id)
        return places.filter { Place.rank($0.kind) < Place.rank(place.kind) && !own.contains($0.id) }
    }

    var body: some View {
        NavigationStack {
            SoftForm {
                LabeledContent("Tên") { TextField(example, text: $place.name).multilineTextAlignment(.trailing) }
                Picker("Loại", selection: $place.kind) {
                    ForEach(Place.kinds, id: \.self) { Label(Place.label($0), systemImage: Place.symbol($0)).tag($0) }
                }
                if place.kind == "site" {
                    LabeledContent("Địa chỉ") { TextField("Không bắt buộc", text: $place.address, axis: .vertical).multilineTextAlignment(.trailing) }
                } else {
                    Picker("Nằm trong", selection: $place.parentId) {
                        Text("Không nằm trong đâu").tag(0)
                        ForEach(places.tree.map(\.0).filter { parents.contains($0) }) { Text(places.path($0.id)).tag($0.id) }
                    }
                }
            }
            .navigationTitle(place.id == 0 ? "Thêm khu vực" : "Sửa khu vực")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    SaveButton(busy: busy, action: save).disabled(place.name.trimmingCharacters(in: .whitespaces).isEmpty)
                }
            }
            .cancels(original != nil && place != original, busy: busy)
            .onAppear { original = original ?? place }
            .onChange(of: place.kind) {
                if !parents.contains(where: { $0.id == place.parentId }) { place.parentId = 0 }
                if place.kind != "site" { place.address = "" }
            }
            .errorAlert($error)
        }
    }

    private var example: String {
        switch place.kind {
        case "site": tr("Nhà ở quê")
        case "building": tr("Nhà chính")
        case "floor": tr("Tầng 1")
        case "room": tr("Phòng khách")
        default: tr("Sân trước")
        }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform(place.id == 0 ? "POST" : "PUT", place.id == 0 ? "/api/places" : "/api/places/\(place.id)", place)
                dismiss()
            } catch { self.error = error }
        }
    }
}

/// What one person may see: everything, or the places and single cameras chosen here.
struct AccessView: View {
    let api: API
    let user: User
    @State private var access: Access
    @State private var places: [Place] = []
    @State private var cameras: [Camera] = []
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var error: Error?

    init(api: API, user: User) {
        self.api = api
        self.user = user
        _access = State(initialValue: user.access ?? Access())
    }

    /// Every place that comes with a chosen one.
    private var covered: Set<Int> { access.places.reduce(into: []) { $0.formUnion(places.inside($1)) } }
    private func seen(_ camera: Camera) -> Bool { covered.contains(camera.placeId ?? 0) || access.cameras.contains(camera.id) }

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    Picker("Được xem", selection: $access.limited) {
                        Text("Mọi camera").tag(false)
                        Text("Khu vực và camera đã chọn").tag(true)
                    }
                    .pickerStyle(.inline).labelsHidden()
                } footer: {
                    Text(access.limited ? "\(user.name) xem được \(cameras.filter { seen($0) }.count) trên \(cameras.count) camera. Sự kiện, cảnh báo và Trợ lý nhà cũng chỉ theo các camera này."
                        : "\(user.name) xem được cả những camera thêm về sau.")
                }
                if access.limited {
                    if !places.isEmpty {
                        Section("Khu vực") {
                            ForEach(places.tree, id: \.0.id) { place, depth in
                                let above = covered.contains(place.id) && !access.places.contains(place.id)
                                Toggle(isOn: Binding(get: { covered.contains(place.id) }, set: { choose(place.id, $0) })) {
                                    Label(place.name, systemImage: Place.symbol(place.kind))
                                    if above { Text("Có sẵn trong khu vực đã chọn") }
                                }
                                .disabled(above)
                                .padding(.leading, CGFloat(depth) * 20)
                            }
                        }
                    }
                    Section("Từng camera") {
                        ForEach(cameras) { camera in
                            let above = covered.contains(camera.placeId ?? 0)
                            Toggle(isOn: Binding(get: { seen(camera) }, set: { on in
                                access.cameras.removeAll { $0 == camera.id }
                                if on { access.cameras.append(camera.id) }
                            })) {
                                Text(camera.name)
                                if above { Text("Có sẵn trong khu vực đã chọn") } else if let id = camera.placeId, id != 0 { Text(places.path(id)) }
                            }
                            .disabled(above)
                        }
                    }
                }
            }
            .navigationTitle(user.name)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { SaveButton(busy: busy, action: save) }
            }
            .cancels(access != (user.access ?? Access()), busy: busy)
            .task {
                do {
                    places = try await api.get("/api/places")
                    cameras = try await api.get("/api/cameras")
                } catch where !error.isCancellation { self.error = error } catch {}
            }
            .errorAlert($error)
        }
    }

    /// A chosen place makes the choices inside it unnecessary.
    private func choose(_ id: Int, _ on: Bool) {
        let inside = places.inside(id)
        access.places.removeAll { inside.contains($0) }
        if on { access.places.append(id) }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform("PUT", "/api/users/\(user.id)/access", access)
                dismiss()
            } catch { self.error = error }
        }
    }
}
