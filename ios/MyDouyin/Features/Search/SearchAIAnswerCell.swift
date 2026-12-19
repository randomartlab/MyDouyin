import UIKit

/// A plugin's AI search answer, above the titles it found.
@MainActor
final class SearchAIAnswerCell: UICollectionViewCell {
    static let reuseId = "SearchAIAnswerCell"

    private let badgeLabel = UILabel()
    private let answerLabel = UILabel()

    override init(frame: CGRect) {
        super.init(frame: frame)
        contentView.backgroundColor = Theme.surface
        contentView.applyContinuousCorners(Theme.Space.md)

        badgeLabel.font = Theme.Font.badge()
        answerLabel.font = Theme.Font.body()
        answerLabel.textColor = Theme.textPrimary
        answerLabel.numberOfLines = 0

        let stack = UIStackView(arrangedSubviews: [badgeLabel, answerLabel])
        stack.axis = .vertical
        stack.spacing = Theme.Space.sm
        stack.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: Theme.Space.md),
            stack.bottomAnchor.constraint(equalTo: contentView.bottomAnchor, constant: -Theme.Space.md),
            stack.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: Theme.Space.lg),
            stack.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -Theme.Space.lg),
        ])
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(answer: String, mode: ModeID) {
        badgeLabel.text = "AI 找片 · \(mode.label)"
        badgeLabel.textColor = Theme.accent(for: mode)
        answerLabel.text = answer
    }
}
