import SwiftUI

struct MapEditor: View {
    let api: API
    @State var map: HouseMap
    var cameras: [Camera]
    var onSave: (HouseMap) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var selected: String?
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
                if map.surfaces.isEmpty {
                    ContentUnavailableView {
                        Label("Dựng mô hình nhà", systemImage: "cube.transparent")
                    } description: {
                        Text(ScanView.isSupported ? "Đi quanh nhà và hướng iPhone vào tường, cửa, đồ đạc."
                            : "iPhone này không có LiDAR. Bạn có thể nhập kích thước từng phòng.")
                    } actions: {
                        if ScanView.isSupported { Button("Quét nhà") { scanning = true }.prominent() }
                        Button("Nhập kích thước phòng") { addingRoom = true }
                    }
                } else {
                    HouseScene(map: map, cameras: cameras, events: [], selected: selected, now: .now, turns: true) { selected = $0 }
                        .accessibilityLabel("Mô hình 3D của nhà")
                    controls
                }
            }
            .navigationTitle("Sửa bản đồ")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { if original == nil || map == original { dismiss() } else { leaving = true } } }
                ToolbarItem(placement: .confirmationAction) { Button("Lưu", action: save).disabled(saving) }
                ToolbarItem(placement: .secondaryAction) {
                    Button("Hoàn tác", systemImage: "arrow.uturn.backward") { if let last = past.popLast() { (undoing, map) = (true, last) } }.disabled(past.isEmpty)
                }
                ToolbarItem(placement: .secondaryAction) {
                    Button(map.surfaces.isEmpty ? "Quét nhà" : "Quét lại nhà", systemImage: "viewfinder") { scanning = true }.disabled(!ScanView.isSupported)
                }
                ToolbarItem(placement: .secondaryAction) { Button("Thêm phòng theo kích thước", systemImage: "plus.square") { addingRoom = true } }
                ToolbarItem(placement: .secondaryAction) { Button("Xoá mô hình", systemImage: "trash", role: .destructive) { clearing = true } }
            }
            .onAppear { (original, selected) = (original ?? map, selected ?? cameras.first?.id) }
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
                Button("Thêm") { if (1 ... 50).contains(width), (1 ... 50).contains(length) { map.addRoom(width: width, length: length) } }
                Button("Huỷ", role: .cancel) {}
            } message: {
                Text("Mỗi chiều từ 1 đến 50 mét. Phòng mới nằm cạnh phòng trước.")
            }
            .confirmationDialog("Xoá mô hình nhà? Vị trí camera vẫn được giữ.", isPresented: $clearing, titleVisibility: .visible) {
                Button("Xoá mô hình", role: .destructive) { map.surfaces = [] }
            }
            .errorAlert($error)
        }
    }

    private var controls: some View {
        SoftForm {
            Picker("Camera", selection: $selected) {
                Text("Chọn camera").tag(String?.none)
                ForEach(cameras) { Text($0.name).tag(Optional($0.id)) }
            }
            if let selected {
                if let i = map.pins.firstIndex(where: { $0.cameraId == selected }) {
                    let (low, high) = HouseMap(surfaces: map.surfaces).bounds // without the cameras, or the range would run from the finger
                    slider("Trái, phải", $map.pins[i].x, (low.x - 5) ... (high.x + 5), "m")
                    slider("Trước, sau", $map.pins[i].z, (low.z - 5) ... (high.z + 5), "m")
                    slider("Độ cao", $map.pins[i].y, 0 ... 12, "m")
                    slider("Hướng nhìn", $map.pins[i].heading, -180 ... 180, "°")
                    slider("Góc nhìn", $map.pins[i].view, 20 ... 180, "°")
                    slider("Tầm nhìn", $map.pins[i].range, 1 ... 30, "m")
                    Button("Bỏ khỏi bản đồ", role: .destructive) { map.pins.removeAll { $0.cameraId == selected } }
                } else {
                    Button("Đặt vào bản đồ") {
                        let (low, high) = map.bounds
                        map.pins.append(.init(cameraId: selected, x: (low.x + high.x) / 2, z: (low.z + high.z) / 2))
                    }
                }
            }
        }
        .frame(maxHeight: 340)
    }

    private func slider(_ label: String, _ value: Binding<Float>, _ range: ClosedRange<Float>, _ unit: String) -> some View {
        let text = value.wrappedValue.formatted(.number.precision(.fractionLength(unit == "m" ? 1 : 0))) + unit
        return LabeledContent {
            Slider(value: value, in: range) { Text(label) }.accessibilityValue(text)
        } label: {
            Text(label)
            Text(text).font(.caption).monospacedDigit()
        }
    }

    private func save() {
        saving = true
        Task {
            defer { saving = false }
            do {
                try await api.perform("PUT", "/api/map", map)
                onSave(map)
                dismiss()
            } catch { self.error = error }
        }
    }
}
