// What the printer's page says while OctoPrint is not connected to the printer.
// Prusa Connect calls that Offline, which does not say who has to do something:
// usually the printer is off, and sometimes somebody has to press Connect.
import { createRawSnippet, mount, unmount } from 'svelte';
import { Alert, Button } from '@prusa/connect-ui/primitives';

import { callsOf, connectorOf, element, text, wait } from './shared.js';

const REFRESH_MS = 3000;
// How often OctoPrint tries again while somebody looks at a printer it lost. A
// printer whose board takes its power from the USB cable gives no sign when it
// is switched on, so trying is the only way to notice.
const AGAIN_MS = 30_000;

export const link = (host) => {
  const { client, t } = host;
  const calls = callsOf(host);
  const connector = connectorOf(host);

  return createRawSnippet((props) => ({
    render: () => '<div></div>',
    setup: (root) => {
      const gone = new AbortController();
      let held;
      let drawn;
      // unit is the printer on this page, and undefined for one of another kind.
      let device;
      let unit;
      let may = true;
      let tried = 0;
      let lost = false;

      const clear = () => {
        if (held) void unmount(held);
        held = undefined;
        root.replaceChildren();
      };

      const connect = () => {
        tried = Date.now();
        return calls.connect(unit, gone.signal).catch((problem) => {
          // Somebody who may only look gets no button.
          if (problem?.status === 403) may = false;
          else throw problem;
        });
      };

      const draw = (words, button, problem) => {
        const next = JSON.stringify([words, button, problem]);
        if (next === drawn) return;
        drawn = next;
        clear();
        // An empty line would still take its share of the space between the others.
        root.style.display = words ? '' : 'none';
        if (!words) return;

        held = mount(Alert, {
          target: root,
          props: {
            children: createRawSnippet(() => ({
              render: () => '<div></div>',
              setup: (node) => {
                Object.assign(node.style, {
                  gridColumn: '1 / -1', display: 'flex', flexWrap: 'wrap', gap: '0.75rem',
                  alignItems: 'center', justifyContent: 'space-between',
                });
                const said = element('div', { flex: '1 1 16rem', minWidth: 0 }, words);
                if (problem) said.append(element('div', { color: 'var(--warning-text)', fontSize: '0.875rem' }, problem));
                node.append(said);
                if (!button) return undefined;

                const one = mount(Button, {
                  target: node,
                  props: {
                    size: 'sm',
                    children: text(t('octoprint.link.connect')),
                    onclick: () => {
                      draw(t('octoprint.link.connecting'), false);
                      void connect().catch((failure) => {
                        tried = 0;
                        draw(words, true, failure instanceof Error ? failure.message : String(failure));
                      });
                    },
                  },
                });
                return () => void unmount(one);
              },
            })),
          },
        });
      };

      const look = async () => {
        if (device !== props.deviceId) {
          const found = await client.getDevice({ path: { device_id: props.deviceId } }, gone.signal);
          device = props.deviceId;
          unit = found.driver === connector ? found.unit_uid : undefined;
          tried = 0;
          lost = false;
        }
        if (!unit) {
          draw();
          return;
        }

        const { links, auto } = await calls.links(gone.signal);
        const state = links[unit];
        if (state === 'failed') lost = true;
        if (['up', 'off', 'apart'].includes(state)) lost = false;

        if (!state || state === 'up') {
          draw();
        } else if (state === 'off') {
          draw(t(auto ? 'octoprint.link.off.auto' : 'octoprint.link.off'));
        } else if (state === 'connecting') {
          draw(t(lost && auto && may ? 'octoprint.link.trying' : 'octoprint.link.connecting'));
        } else {
          const tries = state === 'failed' && auto && may;
          draw(t(tries ? 'octoprint.link.trying' : `octoprint.link.${state}`), may);
          if (tries && Date.now() - tried >= AGAIN_MS) await connect().catch(() => undefined);
        }
      };

      void (async () => {
        while (!gone.signal.aborted) {
          // A page in the background is one nobody looks at.
          if (!document.hidden) await look().catch(() => undefined);
          await wait(REFRESH_MS);
        }
      })();

      return () => {
        gone.abort();
        clear();
      };
    },
  }));
};
