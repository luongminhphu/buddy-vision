import SwiftUI
import UniformTypeIdentifiers

/// The controls below the home's own 3D view, which shows the map while it changes.
struct MapEditor: View {
    let api: API
    @Binding var map: HouseMap
    @Binding var selected: String?
    var cameras: [Camera]
    var onSave: (HouseMap) -> Void

    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @State private var editingScan = false // or a camera
    @State private var part = 0 // the scan that is being edited
    @State private var importing = false
    @State private var preparing = false
    @State private var fresh: [Int: Data] = [:] // scans that only this iPhone has so far
    @State private var sent: [Int: Int] = [:] // their numbers once the server has them
    @State private var scanning = false
    @State private var addingRoom = false
    @State private var clearing = false
    @State private var width: Float = 4
    @State private var length: Float = 5
    @State private var saving = false
    @State private var original: HouseMap?
    @State private var past: [HouseMap] = []
    @State private var touched = Date.distantPast
    @State private var undoing = false
    @State private var leaving = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if map.isEmpty {
                    ContentUnavailableView {
                        Label("Dựng mô hình nhà", systemImage: "cube.transparent")
                    } description: {
                        Text(ScanView.isSupported ? "Đi quanh nhà và hướng iPhone vào tường, cửa, đồ đạc."
                            : "iPhone này không có LiDAR. Bạn có thể nhập kích thước từng phòng.")
                    } actions: {
                        if ScanView.isSupported { Button("Quét nhà") { scanning = true }.prominent() }
                        Button("Nhập tệp GLB từ ứng dụng quét") { importing = true }
                        Button("Nhập kích thước phòng") { addingRoom = true }
                    }
                } else {
                    controls
                }
            }
            .overlay {
                if preparing {
                    ProgressView("Đang chuẩn bị mô hình. Bản quét lớn có thể mất khoảng một phút.").multilineTextAlignment(.center)
                        .padding(24).background(Color.card, in: .rect(cornerRadius: 18)).padding(40)
                }
            }
            .fileImporter(isPresented: $importing, allowedContentTypes: [UTType(filenameExtension: "glb") ?? .data]) { picked in
                switch picked {
                case .success(let file): add(file)
                case .failure(let failure): error = failure
                }
            }
            .navigationTitle("Sửa bản đồ")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { if original == nil || map == original { dismiss() } else { leaving = true } } }
                ToolbarItem(placement: .confirmationAction) { SaveButton(busy: saving, action: save).disabled(preparing) }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Hoàn tác", systemImage: "arrow.uturn.backward") { if let last = past.popLast() { (undoing, map) = (true, last) } }.disabled(past.isEmpty)
                }
                ToolbarItem(placement: .secondaryAction) {
                    Button(map.surfaces.isEmpty ? "Quét nhà" : "Quét lại nhà", systemImage: "viewfinder") { scanning = true }.disabled(!ScanView.isSupported)
                }
                ToolbarItem(placement: .secondaryAction) { Button("Nhập tệp GLB", systemImage: "square.and.arrow.down") { importing = true } }
                ToolbarItem(placement: .secondaryAction) { Button("Thêm phòng theo kích thước", systemImage: "plus.square") { addingRoom = true } }
                ToolbarItem(placement: .secondaryAction) { Button("Xoá tường và phòng", systemImage: "trash", role: .destructive) { clearing = true }.disabled(map.surfaces.isEmpty) }
            }
            .onAppear { (original, selected, part) = (original ?? map, selected ?? cameras.first?.id, part == 0 ? map.scans?.first?.id ?? 0 : part) }
            .onChange(of: map) { before, _ in
                defer { (touched, undoing) = (undoing ? .distantPast : .now, false) }
                if !undoing, Date.now.timeIntervalSince(touched) > 0.8 { past.append(before) } // one drag is one step back
            }
            .confirmationDialog("Bỏ các thay đổi trên bản đồ?", isPresented: $leaving, titleVisibility: .visible) {
                Button("Bỏ thay đổi", role: .destructive) { dismiss() }
            }
            .fullScreenCover(isPresented: $scanning) { ScanView { map.surfaces = $0 } }
            .alert("Kích thước phòng (mét)", isPresented: $addingRoom) {
                TextField("Rộng", value: $width, format: .number).keyboardType(.decimalPad)
                TextField("Dài", value: $length, format: .number).keyboardType(.decimalPad)
                Button("Thêm") { map.addRoom(width: width, length: length) }.disabled(!(1 ... 50).contains(width) || !(1 ... 50).contains(length))
                Button("Huỷ", role: .cancel) {}
            } message: {
                Text("Mỗi chiều từ 1 đến 50 mét. Phòng mới nằm cạnh phòng trước.")
            }
            .confirmationDialog("Xoá tường và phòng đã quét hoặc nhập tay?", isPresented: $clearing, titleVisibility: .visible) {
                Button("Xoá tường và phòng", role: .destructive) { map.surfaces = [] }
            } message: { Text("Vị trí camera và mô hình từ tệp GLB vẫn được giữ.") }
            .errorAlert($error)
        }
    }

    private var controls: some View {
        SoftForm {
            if map.scans?.isEmpty == false {
                Picker("Đang chỉnh", selection: $editingScan) {
                    Text("Camera").tag(false)
                    Text("Mô hình 3D").tag(true)
                }
                .pickerStyle(.segmented)
            }
            if editingScan, let i = map.scans?.firstIndex(where: { $0.id == part }) ?? map.scans?.indices.first { scanControls(i) } else { cameraControls }
        }
    }

    @ViewBuilder
    private func scanControls(_ i: Int) -> some View {
        // A row may ask once more after its scan was removed.
        let scan = Binding(get: { map.scans?.indices.contains(i) == true ? map.scans![i] : .init(id: 0, name: "", min: [0, 0, 0], max: [1, 1, 1]) },
                           set: { if map.scans?.indices.contains(i) == true { map.scans![i] = $0 } })
        let top = max(1, scan.wrappedValue.max.count == 3 ? scan.wrappedValue.max[1] : 1)
        if let scans = map.scans, scans.count > 1 {
            Picker("Mô hình đang sửa", selection: Binding(get: { scan.wrappedValue.id }, set: { part = $0 })) { ForEach(scans) { Text($0.name).tag($0.id) } }
        }
        LabeledContent("Tên") { TextField("Tầng 1", text: scan.name).multilineTextAlignment(.trailing) }
        slider("Trái, phải", scan.x, -50 ... 50, "m")
        slider("Trước, sau", scan.z, -50 ... 50, "m")
        slider("Độ cao sàn", scan.y, -5 ... 30, "m")
        slider("Xoay", scan.turn, -180 ... 180, "°")
        slider("Cắt phần trên", Binding(get: { scan.wrappedValue.cut == 0 ? top : scan.wrappedValue.cut }, set: { scan.wrappedValue.cut = $0 >= top - 0.02 ? 0 : $0 }), 0.5 ... top, "m",
               shown: scan.wrappedValue.cut == 0 ? tr("Không cắt") : nil)
        Button("Xoá mô hình này", role: .destructive) { map.scans?.removeAll { $0.id == scan.wrappedValue.id } }.removes()
    }

    @ViewBuilder
    private var cameraControls: some View {
        HStack(spacing: 0) {
            Text("Camera").accessibilityHidden(true)
            Tip("pins").padding(.vertical, -10)
            Spacer(minLength: 8)
            Picker("Camera", selection: $selected) {
                Text("Chọn camera").tag(String?.none)
                ForEach(cameras) { Text($0.name).tag(Optional($0.id)) }
            }
            .labelsHidden()
        }
        if let selected {
            if let i = map.pins.firstIndex(where: { $0.cameraId == selected }) {
                let (low, high) = HouseMap(surfaces: map.surfaces, scans: map.scans).bounds // without the cameras, or the range would run from the finger
                slider("Trái, phải", $map.pins[i].x, (low.x - 5) ... (high.x + 5), "m")
                slider("Trước, sau", $map.pins[i].z, (low.z - 5) ... (high.z + 5), "m")
                slider("Độ cao", $map.pins[i].y, 0 ... (map.scans?.isEmpty == false ? 33 : 12), "m")
                slider("Hướng nhìn", $map.pins[i].heading, -180 ... 180, "°")
                slider("Góc nhìn", $map.pins[i].view, 20 ... 180, "°")
                slider("Tầm nhìn", $map.pins[i].range, 1 ... 30, "m")
                Button("Bỏ khỏi bản đồ", role: .destructive) { map.pins.removeAll { $0.cameraId == selected } }.removes()
            } else {
                Button("Đặt vào bản đồ") {
                    let (low, high) = map.bounds
                    map.pins.append(.init(cameraId: selected, x: (low.x + high.x) / 2, z: (low.z + high.z) / 2))
                }
            }
        }
    }

    private func slider(_ label: LocalizedStringKey, _ value: Binding<Float>, _ range: ClosedRange<Float>, _ unit: String, shown: String? = nil) -> some View {
        let text = shown ?? value.wrappedValue.formatted(.number.precision(.fractionLength(unit == "m" ? 1 : 0))) + unit
        return LabeledContent {
            Slider(value: value, in: range) { Text(label) }.accessibilityValue(text)
        } label: {
            VStack(alignment: .leading) {
                Text(label)
                Text(text).font(.caption).foregroundStyle(Color.muted).monospacedDigit()
            }
            .frame(minWidth: 116, alignment: .leading) // the tracks begin under one another
        }
    }

    private func add(_ file: URL) {
        preparing = true
        Task {
            defer { preparing = false }
            do {
                let (packed, low, high) = try await Task.detached {
                    let open = file.startAccessingSecurityScopedResource()
                    defer { if open { file.stopAccessingSecurityScopedResource() } }
                    guard try file.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0 <= 300 << 20 else {
                        throw APIError(code: "scan", message: tr("Tệp lớn hơn 300 MB. Hãy quét từng tầng hoặc xuất bản nhẹ hơn."))
                    }
                    let packed = try ScanModels.pack(Data(contentsOf: file))
                    guard packed.file.count <= 40 << 20 else {
                        throw APIError(code: "scan", message: tr("Mô hình vẫn lớn hơn 40 MB sau khi làm nhẹ. Hãy quét từng tầng hoặc xuất bản nhẹ hơn."))
                    }
                    return packed
                }.value
                let id = -1 - fresh.count
                try await session.scans.add(id, packed)
                fresh[id] = packed
                map.add(id, String(file.deletingPathExtension().lastPathComponent.prefix(60)), low, high)
                (part, editingScan) = (id, true)
            } catch let error as APIError { self.error = error } catch {
                self.error = APIError(code: "scan", message: tr("Không đọc được mô hình này. Hãy xuất lại từ ứng dụng quét rồi thử lần nữa."))
            }
        }
    }

    private func save() {
        saving = true
        Task {
            defer { saving = false }
            do {
                var next = map
                next.scans = map.scans ?? [] // left out, the server would keep the old ones
                for i in next.scans!.indices {
                    let id = next.scans![i].id
                    if let model = fresh[id], sent[id] == nil {
                        let reply = try JSONDecoder().decode([String: Int].self, from: await api.data("POST", "/api/scans", model))
                        sent[id] = reply["id"]
                        if let new = reply["id"] { session.scans.rename(id, new) }
                    }
                    next.scans![i].id = sent[id] ?? id
                    if next.scans![i].name.trimmingCharacters(in: .whitespaces).isEmpty { next.scans![i].name = tr("Bản quét") }
                }
                try await api.perform("PUT", "/api/map", next)
                onSave(next)
                dismiss()
            } catch { self.error = error }
        }
    }
}
