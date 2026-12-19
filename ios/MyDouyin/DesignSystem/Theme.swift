import UIKit

/// MyDouyin's settled Porcelain Light & Black Hole Dark palette (derived from internal/app/theme.go),
/// adapted for native iOS / iPadOS UIKit contrast, elevation, and dynamic traits.
enum Theme {

    // MARK: - Dynamic Surfaces

    static let canvas = dynamic(
        light: UIColor(hex: 0xF5F7FB),
        dark: UIColor(hex: 0x000000)
    )

    static let surface = dynamic(
        light: UIColor(hex: 0xFFFFFF),
        dark: UIColor(hex: 0x15161C)
    )

    static let surfaceElevated = dynamic(
        light: UIColor(hex: 0xEDF1F7),
        dark: UIColor(hex: 0x1F2028)
    )

    static let surfacePopover = dynamic(
        light: UIColor(hex: 0xFFFFFF),
        dark: UIColor(hex: 0x1B1C23)
    )

    static let well = dynamic(
        light: UIColor(hex: 0xE4E7EE),
        dark: UIColor(hex: 0x181920)
    )

    // MARK: - Ink Roles (Strictly 3 roles)

    static let textPrimary = dynamic(
        light: UIColor(red: 17 / 255, green: 20 / 255, blue: 30 / 255, alpha: 0.94),
        dark: UIColor(white: 1.0, alpha: 0.94)
    )

    static let textSecondary = dynamic(
        light: UIColor(red: 17 / 255, green: 20 / 255, blue: 30 / 255, alpha: 0.58),
        dark: UIColor(white: 1.0, alpha: 0.58)
    )

    static let textTertiary = dynamic(
        light: UIColor(red: 17 / 255, green: 20 / 255, blue: 30 / 255, alpha: 0.40),
        dark: UIColor(white: 1.0, alpha: 0.36)
    )

    // MARK: - Hairlines & Semantic Colors

    static let hairline = dynamic(
        light: UIColor(red: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.08),
        dark: UIColor(white: 1.0, alpha: 0.10)
    )

    static let hairlineStrong = dynamic(
        light: UIColor(red: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.16),
        dark: UIColor(white: 1.0, alpha: 0.20)
    )

    static let positive = dynamic(
        light: UIColor(hex: 0x16A34A),
        dark: UIColor(hex: 0x30D158)
    )

    static let warning = dynamic(
        light: UIColor(hex: 0xD97706),
        dark: UIColor(hex: 0xFFB020)
    )

    static let danger = dynamic(
        light: UIColor(hex: 0xDC2626),
        dark: UIColor(hex: 0xFF453A)
    )

    static let cardShadowColor = dynamic(
        light: UIColor(red: 15 / 255, green: 23 / 255, blue: 42 / 255, alpha: 0.09),
        dark: UIColor.clear
    )

    // MARK: - Per-Mode Brand Accents (contrast-safe in both Light & Dark)

    static func accent(for mode: ModeID) -> UIColor {
        switch mode {
        case .douyin:
            return dynamic(light: UIColor(hex: 0xE61F47), dark: UIColor(hex: 0xFE2C55))
        case .hongguo:
            return dynamic(light: UIColor(hex: 0xE23D2D), dark: UIColor(hex: 0xFF4D3D))
        case .tiktok:
            return dynamic(light: UIColor(hex: 0x008A82), dark: UIColor(hex: 0x25F4EE))
        case .bili:
            return dynamic(light: UIColor(hex: 0xD64371), dark: UIColor(hex: 0xFB7299))
        case .youtube:
            return dynamic(light: UIColor(hex: 0xD9002B), dark: UIColor(hex: 0xFF284D))
        case .renren:
            return dynamic(light: UIColor(hex: 0x006CE0), dark: UIColor(hex: 0x0A84FF))
        case .tvbox:
            return dynamic(light: UIColor(hex: 0x6242E6), dark: UIColor(hex: 0x8B6FFF))
        case .live:
            return dynamic(light: UIColor(hex: 0x059669), dark: UIColor(hex: 0x10B981))
        case .fanqie:
            return dynamic(light: UIColor(hex: 0xDC4410), dark: UIColor(hex: 0xFA541C))
        case .ximalaya:
            return dynamic(light: UIColor(hex: 0xD94E2C), dark: UIColor(hex: 0xF86442))
        default:
            // A plugin's own accent from its manifest, indigo when it names none.
            return UIColor(coreHex: mode.accentHex) ?? dynamic(light: UIColor(hex: 0x4F46E5), dark: UIColor(hex: 0x7A7DFF))
        }
    }

    static func accentOnFillInk(for mode: ModeID) -> UIColor {
        if mode == .tiktok {
            return dynamic(light: .white, dark: UIColor(hex: 0x071414))
        }
        return .white
    }

    static func readerColors(for paper: ReaderPaperTheme) -> (background: UIColor, surface: UIColor, ink: UIColor, inkDim: UIColor) {
        switch paper {
        case .warmPaper:
            return (UIColor(hex: 0xF7F4EC), UIColor(hex: 0xEDE8DC), UIColor(hex: 0x22201B), UIColor(hex: 0x6B6559))
        case .sageEye:
            return (UIColor(hex: 0xE7EFE6), UIColor(hex: 0xDAE5D8), UIColor(hex: 0x1C271F), UIColor(hex: 0x556659))
        case .oledInk:
            return (UIColor(hex: 0x12110E), UIColor(hex: 0x1E1C17), UIColor(hex: 0xD9D3C3), UIColor(hex: 0x8A8577))
        }
    }

    // MARK: - Spacing & Radii (4pt Grid)

    enum Space {
        static let xs: CGFloat = 4
        static let sm: CGFloat = 8
        static let md: CGFloat = 12
        static let lg: CGFloat = 16
        static let xl: CGFloat = 20
        static let xxl: CGFloat = 24
        static let section: CGFloat = 32
    }

    enum Radius {
        static let badge: CGFloat = 6
        static let control: CGFloat = 12
        static let card: CGFloat = 14
        static let sheet: CGFloat = 20
    }

    // MARK: - Typography

    enum Font {
        static func pageTitle() -> UIFont { .systemFont(ofSize: 26, weight: .semibold) }
        static func sectionTitle() -> UIFont { .systemFont(ofSize: 18, weight: .semibold) }
        static func cardTitle() -> UIFont { .systemFont(ofSize: 15, weight: .medium) }
        static func cardTitleCompact() -> UIFont { .systemFont(ofSize: 14, weight: .medium) }
        static func body() -> UIFont { .systemFont(ofSize: 15, weight: .regular) }
        static func caption() -> UIFont { .systemFont(ofSize: 13, weight: .regular) }
        static func meta() -> UIFont { .systemFont(ofSize: 12, weight: .regular) }
        static func badge() -> UIFont { .systemFont(ofSize: 11, weight: .semibold) }
        static func tabularMeta(size: CGFloat = 12, weight: UIFont.Weight = .medium) -> UIFont {
            .monospacedDigitSystemFont(ofSize: size, weight: weight)
        }
    }

    static func dynamic(light: UIColor, dark: UIColor) -> UIColor {
        UIColor { traits in
            traits.userInterfaceStyle == .dark ? dark : light
        }
    }
}

extension UIColor {
    convenience init(hex: UInt32, alpha: CGFloat = 1.0) {
        let r = CGFloat((hex >> 16) & 0xFF) / 255.0
        let g = CGFloat((hex >> 8) & 0xFF) / 255.0
        let b = CGFloat(hex & 0xFF) / 255.0
        self.init(red: r, green: g, blue: b, alpha: alpha)
    }
}

extension UIView {
    func applyContinuousCorners(_ radius: CGFloat) {
        layer.cornerRadius = radius
        layer.cornerCurve = .continuous
    }

    func applyCardChrome(cornerRadius: CGFloat = Theme.Radius.card) {
        applyContinuousCorners(cornerRadius)
        layer.borderWidth = 1.0 / UIScreen.main.scale
        layer.borderColor = Theme.hairline.resolvedColor(with: traitCollection).cgColor
        if traitCollection.userInterfaceStyle == .light {
            layer.shadowColor = Theme.cardShadowColor.resolvedColor(with: traitCollection).cgColor
            layer.shadowOpacity = 1
            layer.shadowRadius = 10
            layer.shadowOffset = CGSize(width: 0, height: 3)
        } else {
            layer.shadowOpacity = 0
        }
    }
}
