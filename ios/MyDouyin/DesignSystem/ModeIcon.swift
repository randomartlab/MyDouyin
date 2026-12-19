import ObjectiveC
import UIKit

/// A mode's or plugin's icon in any image view: the bundled icon when the app ships one, else
/// the plugin's own icon from the core or its market, shown over a lettered badge in its accent
/// until (or unless) it loads.
@MainActor
enum ModeIcon {
    private enum Key {
        nonisolated(unsafe) static var url: UInt8 = 0
    }

    static func apply(_ mode: ModeID, to view: UIImageView) {
        apply(assetName: mode.iconAssetName, iconURL: mode.iconURL, label: mode.label, accent: Theme.accent(for: mode), to: view)
    }

    static func apply(_ entry: PluginMarketEntry, to view: UIImageView) {
        apply(
            assetName: entry.mode.iconAssetName, iconURL: entry.iconURL, label: entry.label,
            accent: UIColor(coreHex: entry.accentHex) ?? Theme.accent(for: entry.mode), to: view
        )
    }

    static func apply(assetName: String, iconURL: URL?, label: String, accent: UIColor, to view: UIImageView) {
        objc_setAssociatedObject(view, &Key.url, iconURL, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)
        view.backgroundColor = .clear
        if let bundled = UIImage(named: assetName) {
            view.image = bundled
            return
        }
        guard let iconURL else {
            view.image = badge(label: label, accent: accent)
            return
        }
        if let cached = ImagePipeline.shared.cachedImage(for: iconURL) {
            view.image = cached
            return
        }
        view.image = badge(label: label, accent: accent)
        Task { [weak view] in
            guard let image = try? await ImagePipeline.shared.image(for: iconURL, targetPixelSize: CGSize(width: 128, height: 128)),
                  let view, objc_getAssociatedObject(view, &Key.url) as? URL == iconURL else { return }
            view.image = image
        }
    }

    /// The mode's first letter on its accent, for a plugin that ships no icon.
    static func badge(label: String, accent: UIColor) -> UIImage {
        let side: CGFloat = 64
        let letter = label.trimmingCharacters(in: .whitespacesAndNewlines).first.map(String.init) ?? "?"
        return UIGraphicsImageRenderer(size: CGSize(width: side, height: side)).image { _ in
            accent.resolvedColor(with: UITraitCollection(userInterfaceStyle: .dark)).setFill()
            UIBezierPath(roundedRect: CGRect(x: 0, y: 0, width: side, height: side), cornerRadius: side * 0.24).fill()
            let attributes: [NSAttributedString.Key: Any] = [
                .font: UIFont.systemFont(ofSize: side * 0.5, weight: .bold),
                .foregroundColor: UIColor.white,
            ]
            let size = (letter as NSString).size(withAttributes: attributes)
            (letter as NSString).draw(
                at: CGPoint(x: (side - size.width) / 2, y: (side - size.height) / 2),
                withAttributes: attributes
            )
        }
    }
}

extension UIColor {
    /// The core's "#RRGGBB" accent; nil when it is not one.
    convenience init?(coreHex: String) {
        let digits = coreHex.trimmingCharacters(in: .whitespacesAndNewlines).trimmingCharacters(in: ["#"])
        guard digits.count == 6, let value = UInt32(digits, radix: 16) else { return nil }
        self.init(hex: value)
    }
}
