/**
 * The control outside a dialog that was used last. The panel opens its dialogs from state, not from a Radix trigger, so
 * Radix does not know where the focus came from; and Safari does not focus a button that is clicked or tapped.
 */
let last: HTMLElement | null = null

if (typeof document !== 'undefined')
  for (const type of ['focusin', 'click'])
    document.addEventListener(
      type,
      (e) => {
        const el = e.target instanceof Element ? e.target.closest<HTMLElement>('button, a[href], input, textarea') : null
        if (el && !el.closest('[role=dialog]')) last = el
      },
      true,
    )

/** For a dialog's onCloseAutoFocus: back to the control that opened it, when it is still there. */
export function returnFocus(e: Event) {
  if (!last?.isConnected) return
  e.preventDefault()
  last.focus()
}
