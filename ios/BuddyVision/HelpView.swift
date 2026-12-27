import SwiftUI

/// A "?" beside a thing. It explains that thing in a sentence or two, and leads to pictures when there are some.
struct Tip: View {
    private let title: LocalizedStringResource
    private let words: LocalizedStringResource
    private let more: Guide.Topic?
    @State private var open = false
    @State private var reading: Guide.Topic?

    /// The id of a topic, or of one of the tips.
    init(_ id: String) {
        if let topic = Guide.topic(id) { (title, words, more) = (topic.name ?? topic.question, topic.tip, topic) } else {
            let tip = Guide.tips[id] ?? ("", "", nil)
            (title, words, more) = (tip.0, tip.1, tip.2.flatMap(Guide.topic))
        }
    }

    init(option: String, _ words: LocalizedStringResource) { (title, self.words, more) = (LocalizedStringResource(stringLiteral: option), words, Guide.topic("advanced")) }

    var body: some View {
        Button { open = true } label: { Image(systemName: "questionmark.circle").font(.body).frame(width: 44, height: 44).contentShape(.rect) }
            .buttonStyle(.borderless).tint(Color.muted)
            .accessibilityLabel("Giải thích: \(String(localized: title))")
            .popover(isPresented: $open) {
                VStack(alignment: .leading, spacing: 6) {
                    Text(title).font(.headline)
                    Text(words)
                    if let more { Button("Xem hình hướng dẫn") { reading = more }.fontWeight(.semibold).frame(minHeight: 44) }
                }
                .font(.body).textCase(nil).foregroundStyle(.primary).fixedSize(horizontal: false, vertical: true)
                .frame(width: 300, alignment: .leading).padding(.horizontal, 18).padding(.top, 16).padding(.bottom, more == nil ? 16 : 6)
                .presentationCompactAdaptation(.popover)
                .sheet(item: $reading) { TopicSheet(topic: $0) }
            }
    }
}

/// The title of a section with its "?".
struct TipHeader: View {
    var title: LocalizedStringKey
    var tip: String

    init(_ title: LocalizedStringKey, _ tip: String) { (self.title, self.tip) = (title, tip) }

    var body: some View {
        HStack { Text(title); Spacer(); Tip(tip).padding(.vertical, -12).padding(.trailing, -10) }
    }
}

extension View {
    /// The "?" of a whole page.
    func tip(_ id: String) -> some View { toolbar { ToolbarItem(placement: .topBarTrailing) { Tip(id) } } }
}

/// Opens one topic where its problem shows.
struct HelpLink: View {
    private let topic: Guide.Topic?
    @State private var reading: Guide.Topic?

    init(_ id: String) { topic = Guide.topic(id) }

    var body: some View {
        if let topic {
            Button { reading = topic } label: { Label { Text(topic.question) } icon: { Image(systemName: "questionmark.circle") } }.frame(minHeight: 44)
                .sheet(item: $reading) { TopicSheet(topic: $0) }
        }
    }
}

private struct TopicSheet: View {
    var topic: Guide.Topic
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack { TopicView(topic: topic).toolbar { Button("Xong") { dismiss() } } }
    }
}

/// A picture of Trợ giúp. What it shows is said by the words beside it, so VoiceOver skips it.
private struct Shot: View {
    var topic: Guide.Topic
    var number: Int

    var body: some View {
        let name = "guide-\(topic.id)-\(number)"
        let english = Bundle.main.preferredLocalizations.first == "en" && UIImage(named: name + "-en") != nil // most have no words in them
        Image(english ? name + "-en" : name).resizable().aspectRatio(8 / 5, contentMode: .fit).accessibilityHidden(true)
    }
}

/// One question: pictures to follow, a line under each.
struct TopicView: View {
    var topic: Guide.Topic
    var api: API? // only in Trợ giúp itself, which can go on to the page

    @Environment(Session.self) private var session

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                VStack(alignment: .leading, spacing: 8) {
                    Text(topic.question).font(.title2.bold()).accessibilityAddTraits(.isHeader)
                    Text(topic.tip).foregroundStyle(Color.muted)
                }
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 300), spacing: 20, alignment: .top)], spacing: 20) {
                    ForEach(topic.shots.indices, id: \.self) { i in
                        VStack(alignment: .leading, spacing: 0) {
                            Shot(topic: topic, number: i)
                            HStack(alignment: .firstTextBaseline, spacing: 12) {
                                if topic.steps, topic.shots.count > 1 {
                                    Text(verbatim: "\(i + 1)").font(.subheadline.bold()).foregroundStyle(Color.onAccent).frame(minWidth: 28, minHeight: 28).background(.tint, in: .circle).accessibilityHidden(true)
                                }
                                Text(topic.shots[i]).fontWeight(.medium)
                            }
                            .padding(16)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.card).clipShape(.rect(cornerRadius: 18))
                    }
                }
                if let note = topic.note { Label { Text(note) } icon: { Image(systemName: "lightbulb").foregroundStyle(.tint) }.font(.subheadline) }
                if let api, let page = topic.page, !page.forAdmins || session.role == .admin {
                    NavigationLink { screen(page, api) } label: { Text("Mở \(String(localized: page.name))").frame(maxWidth: .infinity, minHeight: 30) }.prominent()
                }
            }
            .padding()
        }
        .background(Color.page)
        .navigationBarTitleDisplayMode(.inline)
    }

    @ViewBuilder
    private func screen(_ page: Guide.Page, _ api: API) -> some View {
        switch page {
        case .firmware: FirmwareView(api: api)
        case .monitor: MonitorView(api: api)
        case .known: KnownView(api: api)
        case .notifications: NotificationsView(api: api)
        case .ai: AIView(api: api)
        case .reminders: GuardView(api: api)
        case .channels: ChannelsView(api: api)
        case .users: UsersView(api: api)
        case .activity: ActivityView(api: api)
        case .account: AccountView(api: api)
        case .order: ArrangeView(api: api)
        case .router: RouterView(api: api)
        case .update: UpdateView(api: api)
        case .backup: BackupView(api: api)
        case .signin: SignInsView(api: api)
        case .problems: ProblemsView(api: api)
        case .homes: SpokesView(api: api)
        case .rhythm: RhythmView(api: api)
        case .gadgets: GadgetsView(api: api)
        case .rules: HomeRulesView(api: api)
        }
    }
}

/// All questions as pictures, with a search.
struct HelpView: View {
    let api: API
    @State private var search = ""

    /// Letters without their marks, as many people type.
    private static func plain(_ text: String) -> String { text.folding(options: [.diacriticInsensitive, .caseInsensitive], locale: nil).replacing("đ", with: "d") }

    /// Topics that have every word that was typed. If none has, those with the most of the longer words.
    private var found: Set<String> {
        let typed = Self.plain(search).split(separator: " ").map(String.init)
        let texts = Guide.chapters.flatMap(\.topics).map { topic in
            (topic.id, Self.plain(([topic.question, topic.tip] + [topic.note].compactMap(\.self) + topic.shots).map { String(localized: $0) }.joined(separator: " ") + " " + topic.also))
        }
        let all = texts.filter { text in typed.allSatisfy { text.1.contains($0) } }
        if !all.isEmpty { return Set(all.map(\.0)) }
        let scores = texts.map { text in (text.0, typed.count { $0.count > 2 && text.1.contains($0) }) }
        let best = scores.map(\.1).max() ?? 0
        return best == 0 ? [] : Set(scores.filter { $0.1 == best }.map(\.0))
    }

    var body: some View {
        NavigationStack {
            let found = found
            ScrollView {
                VStack(alignment: .leading, spacing: 28) {
                    ForEach(Guide.chapters, id: \.symbol) { chapter in
                        let topics = chapter.topics.filter { found.contains($0.id) }
                        if !topics.isEmpty {
                            VStack(alignment: .leading, spacing: 12) {
                                Label { Text(chapter.title) } icon: { Image(systemName: chapter.symbol).foregroundStyle(.tint) }.font(.title3.bold()).accessibilityAddTraits(.isHeader)
                                LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
                                    ForEach(topics) { topic in
                                        NavigationLink { TopicView(topic: topic, api: api) } label: {
                                            VStack(alignment: .leading, spacing: 0) {
                                                Shot(topic: topic, number: topic.cover)
                                                Text(topic.question).font(.subheadline.weight(.semibold)).multilineTextAlignment(.leading).padding(12)
                                                Spacer(minLength: 0)
                                            }
                                            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                                            .background(Color.card).clipShape(.rect(cornerRadius: 18))
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }
                            }
                        }
                    }
                }
                .padding()
            }
            .overlay { if found.isEmpty { ContentUnavailableView.search(text: search) } }
            .background(Color.page)
            .navigationTitle("Trợ giúp")
            .searchable(text: $search, placement: .navigationBarDrawer(displayMode: .always), prompt: "Tìm trong trợ giúp")
        }
    }
}
