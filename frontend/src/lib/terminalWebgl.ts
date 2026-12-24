import type { Terminal } from '@xterm/xterm';
import type { WebglAddon } from '@xterm/addon-webgl';

/** Only visible panes own a GPU context. Disposing the addon restores
 * xterm's DOM renderer without replacing the terminal or its scrollback. */
export function enableWebgl(term: Terminal) {
  let disposed = false;
  let addon: WebglAddon | undefined;
  const dispose = () => {
    disposed = true;
    addon?.dispose();
    addon = undefined;
  };
  void import('@xterm/addon-webgl').then(({ WebglAddon }) => {
    if (disposed) return;
    addon = new WebglAddon();
    addon.onContextLoss(dispose);
    term.loadAddon(addon);
  }).catch(dispose);
  return dispose;
}
