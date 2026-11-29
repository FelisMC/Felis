const SCROLL_HIDE_DELAY_MS = 700;

let installed = false;

export function installScrollReveal(): void {
  if (installed || typeof document === "undefined") return;
  installed = true;

  const timers = new WeakMap<Element, number>();

  document.addEventListener(
    "scroll",
    (event) => {
      const target = event.target === document ? document.documentElement : event.target;
      if (!(target instanceof Element)) return;

      const prev = timers.get(target);
      if (prev !== undefined) window.clearTimeout(prev);
      if (!target.hasAttribute("data-scrolling")) target.setAttribute("data-scrolling", "");

      const timer = window.setTimeout(() => {
        target.removeAttribute("data-scrolling");
        timers.delete(target);
      }, SCROLL_HIDE_DELAY_MS);
      timers.set(target, timer);
    },
    { capture: true, passive: true },
  );
}
