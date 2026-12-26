import SwiftUI

struct CamerasView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera]?
    @State private var events: [CameraEvent] = [] // happening now
    @State private var search = ""
    @State private var onlyTrouble = false
    @State private var refreshed = Date()
    @State private var adding = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: session.layout.tile == "compact" ? 160 : 300), spacing: 16)], spacing: 16) {
                    ForEach(session.layout.sorted(cameras ?? []).filter { (search.isEmpty || $0.name.localizedStandardContains(search)) && (!onlyTrouble || $0.trouble != nil) }) { camera in
                        NavigationLink(value: camera) {
                            VStack(alignment: .leading, spacing: 8) {
                                Snapshot(api: api, camera: camera, refreshed: refreshed)
                                CameraCaption(camera: camera, event: events.first { $0.cameraId == camera.id })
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
            .background(Color.page)
            .navigationTitle("Camera")
            .navigationDestination(for: Camera.self) { CameraView(api: api, camera: $0) }
            .toolbar {
                let bad = (cameras ?? []).filter { $0.trouble != nil }.count
                if bad > 0 || onlyTrouble {
                    ToolbarItem(placement: .topBarLeading) { Toggle("\(bad) đang gặp lỗi", isOn: $onlyTrouble) }
                }
                if session.role == .admin {
                    ToolbarItem(placement: .topBarTrailing) { Button("Thêm camera", systemImage: "plus") { adding = true } }
                }
            }
            .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { AddCamerasView(api: api) }
            .modifier(CameraSearch(on: (cameras?.count ?? 0) > 6, text: $search))
            .refreshable { await load() }
            .task {
                while !Task.isCancelled {
                    await load()
                    try? await Task.sleep(for: .seconds(15))
                }
            }
            .errorAlert($error)
        }
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            refreshed = Date()
            let recent: [CameraEvent] = try await api.get("/api/events")
            events = recent.filter { refreshed.timeIntervalSince($0.date) < HouseScene.activeFor }
        } catch where !error.isCancellation {
            if cameras == nil { self.error = error }
        } catch {}
    }
}

/// Search appears only once there are enough cameras to look for one.
private struct CameraSearch: ViewModifier {
    var on: Bool
    @Binding var text: String

    func body(content: Content) -> some View {
        if on { content.searchable(text: $text, prompt: "Tìm camera") } else { content }
    }
}

/// A camera's name with what is going on there.
struct CameraCaption: View {
    var camera: Camera
    var event: CameraEvent?

    var body: some View {
        HStack {
            Text(camera.name).font(.headline).lineLimit(1)
            Spacer(minLength: 4)
            if let trouble = camera.trouble {
                badge(trouble.label, trouble.symbol, fill: Color(.label), ink: Color(.systemBackground))
            } else if let event {
                badge(event.label, event.symbol, fill: .alert, ink: .black)
            }
        }
        .frame(minHeight: 28)
    }

    private func badge(_ text: String, _ symbol: String, fill: Color, ink: Color) -> some View {
        Label(text, systemImage: symbol).font(.footnote.weight(.semibold)).lineLimit(1)
            .padding(.horizontal, 10).padding(.vertical, 4).foregroundStyle(ink).background(fill, in: .capsule)
    }
}

struct Snapshot: View {
    let api: API
    var camera: Camera
    var refreshed: Date
    var corners: CGFloat = 18
    @State private var image: UIImage?
    @State private var taken = Date()
    @State private var problem: String?

    var body: some View {
        Color(.tertiarySystemFill)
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
            .overlay(alignment: .bottomTrailing) {
                if image != nil { // an old picture says how old it is
                    Text(taken, format: .dateTime.hour().minute()).font(.footnote).monospacedDigit().foregroundStyle(.white)
                        .padding(.horizontal, 8).padding(.vertical, 2).background(.black.opacity(0.68), in: .rect(cornerRadius: 8)).padding(8)
                }
            }
            .clipShape(.rect(cornerRadius: corners))
            .accessibilityElement()
            .accessibilityLabel(problem ?? "Ảnh mới nhất từ \(camera.name)")
            .task(id: refreshed) {
                do {
                    let data = try await api.data("GET", "/api/cameras/\(camera.id)/snapshot?small")
                    image = await UIImage(data: data)?.byPreparingThumbnail(ofSize: CGSize(width: 960, height: 540))
                    taken = Date()
                    problem = image == nil ? "Không đọc được ảnh từ camera." : nil
                } catch where !error.isCancellation {
                    image = nil // an old picture must not pass for the current one
                    problem = error.localizedDescription
                } catch {}
            }
    }
}
