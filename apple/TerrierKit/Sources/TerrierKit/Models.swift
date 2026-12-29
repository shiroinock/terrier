import Foundation

/// 一覧に出る資料 1 件(索引の items の 1 行と、タグ)。
public struct Item: Identifiable, Hashable, Sendable {
    public var id: String
    public var path: String
    public var type: String          // clip | note | video
    public var title: String
    public var url: String?
    public var site: String?
    public var status: String        // inbox | archived
    public var created: String
    public var updated: String
    public var published: String?
    public var thumbnail: String?
    public var excerpt: String
    public var captureState: String?
    public var watchState: String?
    public var videoID: String?
    public var channelName: String?
    public var duration: Int?
    public var shorts: Bool
    public var tags: [String]

    public var isVideo: Bool { type == "video" }

    public init(id: String, path: String, type: String, title: String, url: String? = nil, site: String? = nil, status: String = "inbox",
                created: String = "", updated: String = "", published: String? = nil, thumbnail: String? = nil, excerpt: String = "",
                captureState: String? = nil, watchState: String? = nil, videoID: String? = nil, channelName: String? = nil,
                duration: Int? = nil, shorts: Bool = false, tags: [String] = []) {
        self.id = id; self.path = path; self.type = type; self.title = title; self.url = url; self.site = site; self.status = status
        self.created = created; self.updated = updated; self.published = published; self.thumbnail = thumbnail; self.excerpt = excerpt
        self.captureState = captureState; self.watchState = watchState; self.videoID = videoID; self.channelName = channelName
        self.duration = duration; self.shorts = shorts; self.tags = tags
    }
}

/// X の投稿のカードの中身(索引の cards の 1 行)
public struct PostCard: Hashable, Sendable {
    public var text: String
    public var images: [URL]
    public var quoteAuthor: String?
    public var quoteText: String?

    public init(text: String, images: [URL] = [], quoteAuthor: String? = nil, quoteText: String? = nil) {
        self.text = text; self.images = images; self.quoteAuthor = quoteAuthor; self.quoteText = quoteText
    }
}

public struct CollectionRow: Identifiable, Hashable, Sendable {
    public var id: String
    public var path: String
    public var title: String
    public var kind: String
    public var order: Int
    public var parents: [String]
    public var excerpt: String
}

/// サイドバーのツリーの 1 ノード。コレクションは複数の親を持てるので、同じ ID が複数の場所に出ることがある。
public struct CollectionNode: Identifiable, Hashable, Sendable {
    public var collection: CollectionRow
    public var children: [CollectionNode]?
    public var id: String { path.joined(separator: "/") }
    /// ルートからこのノードまでの ID(SwiftUI の List の ID を一意にするため)
    public var path: [String]
}

public struct Counts: Equatable, Sendable {
    public var inbox = 0
    public var all = 0
    public var unwatched = 0
    public var watched = 0
    public var archived = 0
    public var conflicts = 0
    public var captureFailed = 0

    public init() {}
}

public struct ConflictRow: Identifiable, Hashable, Sendable {
    public var id: String { (itemID ?? "") + kind + paths }
    public var itemID: String?
    public var kind: String
    public var paths: String
    public var detail: String

    public init(itemID: String?, kind: String, paths: String, detail: String) {
        self.itemID = itemID; self.kind = kind; self.paths = paths; self.detail = detail
    }
}

public enum ItemFilter: Hashable, Sendable {
    case inbox
    case all
    case unwatched
    case watched
    case archived
    /// X の投稿(取り込んだブックマークと、共有した投稿の URL)
    case xPosts
    case collection(String)
    case tag(String)
}
