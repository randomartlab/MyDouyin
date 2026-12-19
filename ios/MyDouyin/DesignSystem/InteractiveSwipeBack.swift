import ObjectiveC
import UIKit

@MainActor
private enum SlideBackAssociatedKey {
    static var controller: UInt8 = 0
}

/// Native iOS push/pop-style full-screen modal transition with 1:1 interactive left-edge
/// (or caller-opted full-width) swipe-back dismissal.
@MainActor
final class SlideBackTransitionController: NSObject, UIViewControllerTransitioningDelegate, UIGestureRecognizerDelegate {
    private final class AttachedPan {
        weak var viewController: UIViewController?
        weak var gesture: UIPanGestureRecognizer?
        let edgeWidth: CGFloat
        let allowFullWidth: ((UIPanGestureRecognizer) -> Bool)?
        let shouldBegin: ((UIPanGestureRecognizer) -> Bool)?
        let onWillDismiss: (() -> Void)?
        var touchStartX: CGFloat?

        init(
            viewController: UIViewController,
            gesture: UIPanGestureRecognizer,
            edgeWidth: CGFloat,
            allowFullWidth: ((UIPanGestureRecognizer) -> Bool)?,
            shouldBegin: ((UIPanGestureRecognizer) -> Bool)?,
            onWillDismiss: (() -> Void)?
        ) {
            self.viewController = viewController
            self.gesture = gesture
            self.edgeWidth = edgeWidth
            self.allowFullWidth = allowFullWidth
            self.shouldBegin = shouldBegin
            self.onWillDismiss = onWillDismiss
        }
    }

    private(set) var isInteracting: Bool = false

    private var attachedPans: [ObjectIdentifier: AttachedPan] = [:]
    private var currentInteraction: UIPercentDrivenInteractiveTransition?
    private weak var activePan: UIPanGestureRecognizer?
    private var hapticGenerator: UIImpactFeedbackGenerator?

    @discardableResult
    func attachPan(
        to viewController: UIViewController,
        edgeWidth: CGFloat = 32,
        allowFullWidth: ((UIPanGestureRecognizer) -> Bool)? = nil,
        shouldBegin: ((UIPanGestureRecognizer) -> Bool)? = nil,
        onWillDismiss: (() -> Void)? = nil
    ) -> UIPanGestureRecognizer {
        pruneDetachedPans()
        let pan = UIPanGestureRecognizer(target: self, action: #selector(handlePan(_:)))
        pan.maximumNumberOfTouches = 1
        pan.delegate = self
        viewController.view.addGestureRecognizer(pan)
        attachedPans[ObjectIdentifier(pan)] = AttachedPan(
            viewController: viewController,
            gesture: pan,
            edgeWidth: edgeWidth,
            allowFullWidth: allowFullWidth,
            shouldBegin: shouldBegin,
            onWillDismiss: onWillDismiss
        )
        return pan
    }

    // MARK: - UIViewControllerTransitioningDelegate

    func animationController(
        forPresented presented: UIViewController,
        presenting: UIViewController,
        source: UIViewController
    ) -> (any UIViewControllerAnimatedTransitioning)? {
        SlideBackAnimator(isPresenting: true)
    }

    func animationController(
        forDismissed dismissed: UIViewController
    ) -> (any UIViewControllerAnimatedTransitioning)? {
        SlideBackAnimator(isPresenting: false)
    }

    func interactionControllerForDismissal(
        using animator: any UIViewControllerAnimatedTransitioning
    ) -> (any UIViewControllerInteractiveTransitioning)? {
        isInteracting ? currentInteraction : nil
    }

    // MARK: - UIGestureRecognizerDelegate

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard let pan = gestureRecognizer as? UIPanGestureRecognizer,
              let attached = attachedPans[ObjectIdentifier(pan)],
              let view = pan.view else {
            return false
        }
        if Self.isInsideSlider(touch.view, boundary: view) {
            return false
        }
        let startX = touch.location(in: view).x
        attached.touchStartX = startX
        if attached.allowFullWidth == nil && startX > attached.edgeWidth {
            return false
        }
        return true
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let pan = gestureRecognizer as? UIPanGestureRecognizer,
              let attached = attachedPans[ObjectIdentifier(pan)],
              let vc = attached.viewController,
              let view = pan.view else {
            return false
        }
        guard !isInteracting,
              vc.presentingViewController != nil,
              vc.presentedViewController == nil,
              vc.transitionCoordinator == nil else {
            return false
        }

        let velocity = pan.velocity(in: view)
        guard velocity.x > 0, velocity.x > abs(velocity.y) * 1.15 else {
            return false
        }

        let startX = attached.touchStartX ?? (pan.location(in: view).x - pan.translation(in: view).x)
        let withinEdge = startX <= attached.edgeWidth
        let fullWidthAllowed = attached.allowFullWidth?(pan) ?? false
        guard withinEdge || fullWidthAllowed else {
            return false
        }

        return attached.shouldBegin?(pan) ?? true
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard let pan = gestureRecognizer as? UIPanGestureRecognizer,
              attachedPans[ObjectIdentifier(pan)] != nil,
              let hostView = pan.view,
              let otherPan = otherGestureRecognizer as? UIPanGestureRecognizer,
              otherPan !== pan,
              let scrollView = otherPan.view as? UIScrollView,
              otherPan === scrollView.panGestureRecognizer else {
            return false
        }
        return scrollView.isDescendant(of: hostView)
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        false
    }

    // MARK: - Pan Handling

    @objc private func handlePan(_ pan: UIPanGestureRecognizer) {
        let key = ObjectIdentifier(pan)
        guard let attached = attachedPans[key], let view = pan.view else {
            return
        }

        switch pan.state {
        case .began:
            guard !isInteracting,
                  let vc = attached.viewController,
                  vc.presentingViewController != nil,
                  vc.transitionCoordinator == nil else {
                return
            }
            let interaction = UIPercentDrivenInteractiveTransition()
            interaction.completionCurve = .easeOut
            currentInteraction = interaction
            activePan = pan
            isInteracting = true

            let haptic = UIImpactFeedbackGenerator(style: .light)
            haptic.prepare()
            hapticGenerator = haptic

            let coordSpace = view.window ?? view.superview ?? view
            pan.setTranslation(.zero, in: coordSpace)

            attached.onWillDismiss?()
            vc.dismiss(animated: true)

            if vc.transitionCoordinator == nil {
                finishInteractionCleanup(for: attached)
            }

        case .changed:
            guard isInteracting, activePan === pan, let interaction = currentInteraction else { return }
            let coordSpace = view.window ?? view.superview ?? view
            let width = max(coordSpace.bounds.width, view.bounds.width, 1)
            let progress = min(max(pan.translation(in: coordSpace).x / width, 0), 0.999)
            interaction.update(progress)

        case .ended:
            guard isInteracting, activePan === pan, let interaction = currentInteraction else {
                attached.touchStartX = nil
                return
            }
            let coordSpace = view.window ?? view.superview ?? view
            let width = max(coordSpace.bounds.width, view.bounds.width, 1)
            let translationX = pan.translation(in: coordSpace).x
            let velocityX = pan.velocity(in: coordSpace).x
            let progress = min(max(translationX / width, 0), 1)
            let shouldFinish = (progress > 0.30 && velocityX >= -300) || velocityX > 650

            if shouldFinish {
                (hapticGenerator ?? UIImpactFeedbackGenerator(style: .light)).impactOccurred()
                interaction.completionSpeed = min(max(abs(velocityX) / width * 0.45, 0.85), 1.6)
                interaction.finish()
            } else {
                interaction.completionSpeed = 0.85
                interaction.cancel()
            }
            finishInteractionCleanup(for: attached)

        case .cancelled, .failed:
            if isInteracting, activePan === pan {
                currentInteraction?.completionSpeed = 0.85
                currentInteraction?.cancel()
                finishInteractionCleanup(for: attached)
            } else {
                attached.touchStartX = nil
            }

        default:
            break
        }
    }

    private func finishInteractionCleanup(for attached: AttachedPan) {
        isInteracting = false
        currentInteraction = nil
        activePan = nil
        hapticGenerator = nil
        attached.touchStartX = nil
    }

    private func pruneDetachedPans() {
        attachedPans = attachedPans.filter { _, entry in
            entry.gesture != nil && entry.viewController != nil
        }
    }

    private static func isInsideSlider(_ touchedView: UIView?, boundary: UIView) -> Bool {
        var current = touchedView
        while let node = current {
            if node is UISlider { return true }
            if node === boundary { break }
            current = node.superview
        }
        return false
    }
}

@MainActor
extension UIViewController {
    var slideBackTransition: SlideBackTransitionController? {
        objc_getAssociatedObject(self, &SlideBackAssociatedKey.controller) as? SlideBackTransitionController
    }

    @discardableResult
    func installSlideBackTransition() -> SlideBackTransitionController {
        let controller: SlideBackTransitionController
        if let existing = slideBackTransition {
            controller = existing
        } else {
            controller = SlideBackTransitionController()
            objc_setAssociatedObject(
                self,
                &SlideBackAssociatedKey.controller,
                controller,
                .OBJC_ASSOCIATION_RETAIN_NONATOMIC
            )
        }
        modalPresentationStyle = .fullScreen
        transitioningDelegate = controller
        return controller
    }
}

// MARK: - Present & Dismiss Animator

@MainActor
private final class SlideBackAnimator: NSObject, UIViewControllerAnimatedTransitioning {
    private struct SavedShadow {
        let color: CGColor?
        let opacity: Float
        let radius: CGFloat
        let offset: CGSize
        let path: CGPath?
    }

    private let isPresenting: Bool

    init(isPresenting: Bool) {
        self.isPresenting = isPresenting
        super.init()
    }

    func transitionDuration(using transitionContext: (any UIViewControllerContextTransitioning)?) -> TimeInterval {
        isPresenting ? 0.30 : 0.28
    }

    func animateTransition(using transitionContext: any UIViewControllerContextTransitioning) {
        if isPresenting {
            animatePresent(using: transitionContext)
        } else {
            animateDismiss(using: transitionContext)
        }
    }

    private func animatePresent(using transitionContext: any UIViewControllerContextTransitioning) {
        guard let toVC = transitionContext.viewController(forKey: .to),
              let toView = transitionContext.view(forKey: .to) ?? toVC.view else {
            transitionContext.completeTransition(false)
            return
        }
        let fromView = transitionContext.view(forKey: .from) ?? transitionContext.viewController(forKey: .from)?.view
        let container = transitionContext.containerView
        let contextFinalFrame = transitionContext.finalFrame(for: toVC)
        let finalFrame = contextFinalFrame.isEmpty ? container.bounds : contextFinalFrame
        let width = max(finalFrame.width, container.bounds.width, 1)

        let dimView = UIView(frame: container.bounds)
        dimView.backgroundColor = .black
        dimView.alpha = 0
        dimView.isUserInteractionEnabled = false

        toView.transform = .identity
        toView.frame = finalFrame
        let savedShadow = Self.applyEdgeShadow(to: toView)

        container.addSubview(dimView)
        container.addSubview(toView)
        toView.layoutIfNeeded()
        toView.transform = CGAffineTransform(translationX: width, y: 0)

        let duration = transitionDuration(using: transitionContext)
        UIView.animate(withDuration: duration, delay: 0, options: [.curveEaseOut]) {
            toView.transform = .identity
            fromView?.transform = CGAffineTransform(translationX: -0.24 * width, y: 0)
            dimView.alpha = 0.18
        } completion: { _ in
            let completed = !transitionContext.transitionWasCancelled
            fromView?.transform = .identity
            toView.transform = .identity
            Self.restoreShadow(savedShadow, on: toView)
            dimView.removeFromSuperview()
            if !completed {
                toView.removeFromSuperview()
            }
            transitionContext.completeTransition(completed)
        }
    }

    private func animateDismiss(using transitionContext: any UIViewControllerContextTransitioning) {
        guard let fromVC = transitionContext.viewController(forKey: .from),
              let fromView = transitionContext.view(forKey: .from) ?? fromVC.view else {
            transitionContext.completeTransition(false)
            return
        }
        let toVC = transitionContext.viewController(forKey: .to)
        let toView = transitionContext.view(forKey: .to) ?? toVC?.view
        let container = transitionContext.containerView

        let contextInitialFrom = transitionContext.initialFrame(for: fromVC)
        let initialFromFrame = contextInitialFrom.isEmpty ? fromView.frame : contextInitialFrom
        let contextFinalTo = toVC.map { transitionContext.finalFrame(for: $0) } ?? .zero
        let finalToFrame = contextFinalTo.isEmpty ? container.bounds : contextFinalTo
        let width = max(container.bounds.width, fromView.bounds.width, 1)

        let dimView = UIView(frame: container.bounds)
        dimView.backgroundColor = .black
        dimView.alpha = 0.18
        dimView.isUserInteractionEnabled = false

        var insertedDetachedToView = false
        if let toView {
            toView.transform = .identity
            toView.frame = finalToFrame
            if toView.superview == nil {
                container.insertSubview(toView, belowSubview: fromView)
                insertedDetachedToView = true
            } else if toView.superview === container {
                container.insertSubview(toView, belowSubview: fromView)
            }
            toView.layoutIfNeeded()
            toView.transform = CGAffineTransform(translationX: -0.24 * width, y: 0)
        }

        container.insertSubview(dimView, belowSubview: fromView)
        let savedShadow = Self.applyEdgeShadow(to: fromView)

        let duration = transitionDuration(using: transitionContext)
        let options: UIView.AnimationOptions = transitionContext.isInteractive ? [.curveLinear] : [.curveEaseOut]

        UIView.animate(withDuration: duration, delay: 0, options: options) {
            fromView.transform = CGAffineTransform(translationX: width, y: 0)
            toView?.transform = .identity
            dimView.alpha = 0
        } completion: { _ in
            let cancelled = transitionContext.transitionWasCancelled
            toView?.transform = .identity
            fromView.transform = .identity
            Self.restoreShadow(savedShadow, on: fromView)
            dimView.removeFromSuperview()

            if cancelled {
                if insertedDetachedToView {
                    toView?.removeFromSuperview()
                }
                fromView.frame = initialFromFrame
            }
            transitionContext.completeTransition(!cancelled)
        }
    }

    private static func applyEdgeShadow(to view: UIView) -> SavedShadow {
        let layer = view.layer
        let saved = SavedShadow(
            color: layer.shadowColor,
            opacity: layer.shadowOpacity,
            radius: layer.shadowRadius,
            offset: layer.shadowOffset,
            path: layer.shadowPath
        )
        layer.shadowColor = UIColor.black.cgColor
        layer.shadowOpacity = 0.22
        layer.shadowRadius = 12
        layer.shadowOffset = CGSize(width: -4, height: 0)
        layer.shadowPath = UIBezierPath(rect: view.bounds).cgPath
        return saved
    }

    private static func restoreShadow(_ saved: SavedShadow, on view: UIView) {
        let layer = view.layer
        layer.shadowColor = saved.color
        layer.shadowOpacity = saved.opacity
        layer.shadowRadius = saved.radius
        layer.shadowOffset = saved.offset
        layer.shadowPath = saved.path
    }
}
