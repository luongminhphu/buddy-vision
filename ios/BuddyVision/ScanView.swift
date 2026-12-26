import simd
import SwiftUI
#if !targetEnvironment(simulator)
import RoomPlan

/// Walks the person through a LiDAR scan and hands back the surfaces.
struct ScanView: View {
    static var isSupported: Bool { RoomCaptureSession.isSupported }

    var onDone: ([HouseMap.Surface]) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var scanner = Scanner()

    var body: some View {
        ScanCapture(view: scanner.view)
            .ignoresSafeArea()
            .safeAreaInset(edge: .bottom) {
                HStack {
                    Button("Huỷ", role: .cancel) { scanner.cancel(); dismiss() }
                    Spacer()
                    Button(scanner.building ? "Đang dựng mô hình" : "Xong") { scanner.finish() }
                        .buttonStyle(.borderedProminent)
                        .disabled(scanner.building)
                }
                .padding()
                .background(.bar)
            }
            .onAppear {
                scanner.onDone = { onDone($0); dismiss() }
                scanner.start()
            }
            .errorAlert($scanner.error)
            .persistentSystemOverlays(.hidden)
    }
}

private struct ScanCapture: UIViewRepresentable {
    let view: RoomCaptureView
    func makeUIView(context: Context) -> RoomCaptureView { view }
    func updateUIView(_: RoomCaptureView, context: Context) {}
}

@Observable
final class Scanner: NSObject, RoomCaptureSessionDelegate {
    let view = RoomCaptureView(frame: .zero)
    var building = false
    var error: Error?
    @ObservationIgnored var onDone: ([HouseMap.Surface]) -> Void = { _ in }
    @ObservationIgnored private var cancelled = false

    func start() {
        view.captureSession.delegate = self
        view.captureSession.run(configuration: .init())
    }

    func finish() {
        building = true
        view.captureSession.stop()
    }

    func cancel() {
        cancelled = true
        view.captureSession.stop()
    }

    nonisolated func captureSession(_: RoomCaptureSession, didEndWith data: CapturedRoomData, error: (any Error)?) {
        Task { @MainActor in await build(data, error) }
    }

    private func build(_ data: CapturedRoomData, _ failure: (any Error)?) async {
        guard !cancelled else { return }
        defer { building = false }
        if let failure { error = failure; return }
        do {
            let room = try await RoomBuilder(options: [.beautifyObjects]).capturedRoom(from: data)
            let surfaces = [("wall", room.walls), ("door", room.doors), ("window", room.windows), ("opening", room.openings), ("floor", room.floors)]
                .flatMap { kind, list in list.map { HouseMap.Surface(kind: kind, size: $0.dimensions.list, transform: $0.transform.list) } }
            onDone(surfaces + room.objects.map { .init(kind: "object", size: $0.dimensions.list, transform: $0.transform.list) })
        } catch {
            self.error = error
        }
    }
}

private extension SIMD3<Float> {
    var list: [Float] { [x, y, z] }
}

private extension simd_float4x4 {
    var list: [Float] { [columns.0, columns.1, columns.2, columns.3].flatMap { [$0.x, $0.y, $0.z, $0.w] } }
}
#else
/// The simulator has no LiDAR and no RoomPlan capture.
struct ScanView: View {
    static let isSupported = false
    var onDone: ([HouseMap.Surface]) -> Void
    var body: some View { EmptyView() }
}
#endif
