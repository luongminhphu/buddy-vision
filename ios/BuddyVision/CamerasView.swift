import SwiftUI

struct CamerasView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera]?
    @State private var refreshed = Date()
    @State private var adding = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: session.layout.tile == "compact" ? 160 : 300), spacing: 16)], spacing: 16) {
                    ForEach(session.layout.sorted(cameras ?? [])) { camera in
                        NavigationLink(value: camera) {
                            VStack(alignment: .leading, spacing: 8) {
                                Snapshot(api: api, camera: camera, refreshed: refreshed)
                                HStack {
                                    Text(camera.name).font(.headline)
                                    Spacer()
                                    Text(refreshed, format: .dateTime.hour().minute()).font(.subheadline).monospacedDigit().foregroundStyle(Color.muted)
                                }
                            }
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding()
            }
            .overlay {
                if cameras == nil, error == nil { ProgressView() }
                if cameras?.isEmpty == true {
                    ContentUnavailableView {
                        Label("Chưa có camera", systemImage: "web.camera")
                    } description: {
                        Text(session.role == .admin ? "Buddy Vision tự tìm camera của mọi hãng trong mạng nhà bạn." : "Quản trị viên chưa thêm camera nào.")
                    } actions: {
                        if session.role == .admin { Button("Tìm camera") { adding = true }.prominent() }
                    }
                }
            }
            .navigationTitle("Camera")
            .navigationDestination(for: Camera.self) { CameraView(api: api, camera: $0) }
            .toolbar {
                if session.role == .admin { Button("Thêm camera", systemImage: "plus") { adding = true } }
            }
            .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { AddCamerasView(api: api) }
            .refreshable { await load() }
            .onAppear { Task { await load() } }
            .errorAlert($error)
        }
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            refreshed = Date()
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

struct Snapshot: View {
    let api: API
    var camera: Camera
    var refreshed: Date
    @State private var image: UIImage?
    @State private var problem: String?

    var body: some View {
        Color(.secondarySystemBackground)
            .aspectRatio(16 / 9, contentMode: .fit)
            .overlay {
                if let image {
                    Image(uiImage: image).resizable().scaledToFill()
                } else if let problem {
                    Label(problem, systemImage: "wifi.slash").font(.footnote).foregroundStyle(Color.muted).padding()
                } else {
                    ProgressView()
                }
            }
            .clipShape(.rect(cornerRadius: 18))
            .accessibilityElement()
            .accessibilityLabel(problem ?? "Ảnh mới nhất từ \(camera.name)")
            .task(id: refreshed) {
                do {
                    let data = try await api.data("GET", "/api/cameras/\(camera.id)/snapshot")
                    image = await UIImage(data: data)?.byPreparingThumbnail(ofSize: CGSize(width: 960, height: 540))
                    problem = image == nil ? "Không đọc được ảnh từ camera." : nil
                } catch where !error.isCancellation {
                    image = nil // an old picture must not pass for the current one
                    problem = error.localizedDescription
                } catch {}
            }
    }
}
