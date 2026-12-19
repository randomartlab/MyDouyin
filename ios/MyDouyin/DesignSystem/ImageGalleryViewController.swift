import UIKit

/// Full-screen pictures: swipe between them, pinch or double-tap to zoom, tap or drag down to close,
/// and save the one on screen to Photos.
@MainActor
final class ImageGalleryViewController: UIViewController, UICollectionViewDataSource, UICollectionViewDelegateFlowLayout {
    private let urls: [URL]
    private var index: Int
    private let collection: UICollectionView
    private let pageLabel = UILabel()
    private let closeButton = UIButton(type: .system)
    private let saveButton = UIButton(type: .system)
    private var didScrollToStart = false

    init(urls: [URL], startIndex: Int) {
        self.urls = urls
        index = min(max(0, startIndex), max(0, urls.count - 1))
        let layout = UICollectionViewFlowLayout()
        layout.scrollDirection = .horizontal
        layout.minimumLineSpacing = 0
        layout.minimumInteritemSpacing = 0
        collection = UICollectionView(frame: .zero, collectionViewLayout: layout)
        super.init(nibName: nil, bundle: nil)
        modalPresentationStyle = .overFullScreen
        modalTransitionStyle = .crossDissolve
        modalPresentationCapturesStatusBarAppearance = true
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var prefersStatusBarHidden: Bool { true }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black

        collection.backgroundColor = .clear
        collection.isPagingEnabled = true
        collection.showsHorizontalScrollIndicator = false
        collection.contentInsetAdjustmentBehavior = .never
        collection.dataSource = self
        collection.delegate = self
        collection.register(ZoomImageCell.self, forCellWithReuseIdentifier: "image")
        collection.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(collection)

        pageLabel.font = Theme.Font.tabularMeta(size: 14, weight: .semibold)
        pageLabel.textColor = .white
        pageLabel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(pageLabel)

        configureChrome(closeButton, symbol: "xmark", label: "关闭")
        closeButton.addAction(UIAction { [weak self] _ in self?.dismiss(animated: true) }, for: .touchUpInside)
        configureChrome(saveButton, symbol: "arrow.down.to.line", label: "保存图片")
        saveButton.addAction(UIAction { [weak self] _ in self?.saveCurrent() }, for: .touchUpInside)

        NSLayoutConstraint.activate([
            collection.topAnchor.constraint(equalTo: view.topAnchor),
            collection.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collection.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            collection.bottomAnchor.constraint(equalTo: view.bottomAnchor),

            closeButton.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: 8),
            closeButton.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 16),
            pageLabel.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            pageLabel.centerYAnchor.constraint(equalTo: closeButton.centerYAnchor),
            saveButton.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor, constant: -16),
            saveButton.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -20),
        ])

        let pan = UIPanGestureRecognizer(target: self, action: #selector(handleDismissPan(_:)))
        pan.delegate = self
        view.addGestureRecognizer(pan)
        refreshPage()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        collection.collectionViewLayout.invalidateLayout()
        guard !didScrollToStart, collection.bounds.width > 0 else { return }
        didScrollToStart = true
        collection.layoutIfNeeded()
        collection.scrollToItem(at: IndexPath(item: index, section: 0), at: .centeredHorizontally, animated: false)
    }

    private func configureChrome(_ button: UIButton, symbol: String, label: String) {
        var config = UIButton.Configuration.filled()
        config.image = UIImage(systemName: symbol, withConfiguration: UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold))
        config.baseBackgroundColor = UIColor(white: 1, alpha: 0.16)
        config.baseForegroundColor = .white
        config.cornerStyle = .capsule
        config.contentInsets = NSDirectionalEdgeInsets(top: 10, leading: 10, bottom: 10, trailing: 10)
        button.configuration = config
        button.accessibilityLabel = label
        button.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(button)
    }

    private func refreshPage() {
        pageLabel.text = urls.count > 1 ? "\(index + 1) / \(urls.count)" : nil
    }

    private var currentCell: ZoomImageCell? {
        collection.cellForItem(at: IndexPath(item: index, section: 0)) as? ZoomImageCell
    }

    private func saveCurrent() {
        guard let image = currentCell?.image else {
            ToastPresenter.show("图片还没加载完", in: self)
            return
        }
        UIImageWriteToSavedPhotosAlbum(image, self, #selector(image(_:didFinishSavingWithError:contextInfo:)), nil)
    }

    @objc private func image(_ image: UIImage, didFinishSavingWithError error: Error?, contextInfo: UnsafeRawPointer) {
        ToastPresenter.show(error == nil ? "已保存到相册" : "保存失败：\(error?.localizedDescription ?? "")", in: self)
    }

    @objc private func handleDismissPan(_ pan: UIPanGestureRecognizer) {
        let dy = pan.translation(in: view).y
        switch pan.state {
        case .changed:
            let progress = min(1, abs(dy) / 300)
            collection.transform = CGAffineTransform(translationX: 0, y: dy).scaledBy(x: 1 - progress * 0.2, y: 1 - progress * 0.2)
            view.backgroundColor = UIColor(white: 0, alpha: 1 - progress)
            [pageLabel, closeButton, saveButton].forEach { $0.alpha = 1 - progress * 2 }
        case .ended, .cancelled:
            if abs(dy) > 120 || abs(pan.velocity(in: view).y) > 900 {
                dismiss(animated: true)
            } else {
                UIView.animate(withDuration: 0.22) {
                    self.collection.transform = .identity
                    self.view.backgroundColor = .black
                    [self.pageLabel, self.closeButton, self.saveButton].forEach { $0.alpha = 1 }
                }
            }
        default:
            break
        }
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int { urls.count }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: "image", for: indexPath) as! ZoomImageCell
        cell.configure(urls[indexPath.item])
        cell.onSingleTap = { [weak self] in self?.dismiss(animated: true) }
        return cell
    }

    func collectionView(_ collectionView: UICollectionView, layout: UICollectionViewLayout, sizeForItemAt indexPath: IndexPath) -> CGSize {
        collectionView.bounds.size
    }

    func scrollViewDidEndDecelerating(_ scrollView: UIScrollView) {
        guard scrollView.bounds.width > 0 else { return }
        index = Int(round(scrollView.contentOffset.x / scrollView.bounds.width))
        refreshPage()
    }
}

extension ImageGalleryViewController: UIGestureRecognizerDelegate {
    /// Only a mostly vertical drag on an unzoomed picture closes the gallery.
    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let pan = gestureRecognizer as? UIPanGestureRecognizer else { return true }
        let velocity = pan.velocity(in: view)
        return abs(velocity.y) > abs(velocity.x) * 1.4 && (currentCell?.isZoomed ?? false) == false
    }
}

@MainActor
private final class ZoomImageCell: UICollectionViewCell, UIScrollViewDelegate {
    var onSingleTap: (() -> Void)?
    private let scroll = UIScrollView()
    private let imageView = UIImageView()
    private let spinner = UIActivityIndicatorView(style: .medium)
    private let loader = RemoteImageLoader()

    var image: UIImage? { imageView.image }
    var isZoomed: Bool { scroll.zoomScale > scroll.minimumZoomScale + 0.01 }

    override init(frame: CGRect) {
        super.init(frame: frame)
        scroll.delegate = self
        scroll.minimumZoomScale = 1
        scroll.maximumZoomScale = 4
        scroll.showsVerticalScrollIndicator = false
        scroll.showsHorizontalScrollIndicator = false
        scroll.contentInsetAdjustmentBehavior = .never
        scroll.frame = contentView.bounds
        scroll.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        contentView.addSubview(scroll)
        imageView.contentMode = .scaleAspectFit
        scroll.addSubview(imageView)
        spinner.color = .white
        spinner.hidesWhenStopped = true
        spinner.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(spinner)
        NSLayoutConstraint.activate([
            spinner.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
            spinner.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
        ])

        let doubleTap = UITapGestureRecognizer(target: self, action: #selector(handleDoubleTap(_:)))
        doubleTap.numberOfTapsRequired = 2
        scroll.addGestureRecognizer(doubleTap)
        let singleTap = UITapGestureRecognizer(target: self, action: #selector(handleSingleTap))
        singleTap.require(toFail: doubleTap)
        scroll.addGestureRecognizer(singleTap)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(_ url: URL) {
        scroll.zoomScale = 1
        spinner.startAnimating()
        loader.load(url) { [weak self] image, _ in
            guard let self else { return }
            self.imageView.image = image
            if image != nil { self.spinner.stopAnimating() }
            self.setNeedsLayout()
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard scroll.zoomScale == 1 else { return }
        imageView.frame = scroll.bounds
        scroll.contentSize = scroll.bounds.size
    }

    func viewForZooming(in scrollView: UIScrollView) -> UIView? { imageView }

    @objc private func handleDoubleTap(_ tap: UITapGestureRecognizer) {
        if isZoomed {
            scroll.setZoomScale(1, animated: true)
        } else {
            let point = tap.location(in: imageView)
            let side = scroll.bounds.size
            let scale: CGFloat = 2.5
            let rect = CGRect(x: point.x - side.width / scale / 2, y: point.y - side.height / scale / 2, width: side.width / scale, height: side.height / scale)
            scroll.zoom(to: rect, animated: true)
        }
    }

    @objc private func handleSingleTap() {
        onSingleTap?()
    }
}
