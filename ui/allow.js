// The window that says what is left to do in OctoPrint. Approving a printer here
// is one half: OctoPrint asks for a permission of its own, and nothing on this
// server can give it.
import { createRawSnippet, mount, tick, unmount } from 'svelte';
import { Button, GuidedDialog, StepList } from '@prusa/connect-ui/primitives';

import { text } from './shared.js';

// explain opens the window over the page and answers a function that closes it.
// A person may close it and still press Allow: whoever opened it keeps waiting.
export const explain = ({ t }, { name, address, onclose }) => {
  const target = document.createElement('div');
  document.body.append(target);

  // parts mounts components into one element of a snippet, and takes them away
  // with it.
  const parts = (style, list) =>
    createRawSnippet(() => ({
      render: () => '<div></div>',
      setup: (node) => {
        Object.assign(node.style, style);
        // The steps are listed in full, so their short form in the header goes.
        // The window is around this element only once it is drawn.
        void tick().then(() => {
          const short = node.closest('[data-slot="dialog-content"]')?.querySelector('[data-slot="stepper"]');
          if (short) short.style.display = 'none';
        });
        const held = list().map(([component, props]) => mount(component, { target: node, props }));
        return () => held.forEach((one) => void unmount(one));
      },
    }));

  const steps = ['approved', 'open', 'press'].map((id) => ({
    id,
    label: t(`octoprint.allow.${id}`),
    description: t(`octoprint.allow.${id}.note`),
  }));

  let open = true;
  const close = () => {
    if (!open) return;
    open = false;
    void unmount(window_, { outro: true }).finally(() => target.remove());
  };
  const leave = () => {
    close();
    onclose?.();
  };

  const window_ = mount(GuidedDialog, {
    target,
    props: {
      open: true,
      title: t('octoprint.allow.title'),
      description: t('octoprint.allow.lead', { name }),
      steps: [
        { id: 'here', label: t('octoprint.allow.here') },
        { id: 'there', label: t('octoprint.allow.there') },
      ],
      current: 1,
      status: 'waiting',
      waitingMessage: t('octoprint.allow.waiting'),
      help: parts({ marginTop: '0.75rem' }, () => [
        [StepList, { label: t('octoprint.allow.title'), steps, current: 1, connected: true }],
      ]),
      endActions: parts({ display: 'flex', flexWrap: 'wrap', gap: '0.5rem', justifyContent: 'flex-end' }, () => [
        [Button, { variant: 'secondary', onclick: leave, children: text(t('octoprint.allow.later')) }],
        [
          Button,
          {
            onclick: () => window.open(address, '_blank', 'noopener'),
            children: text(t('octoprint.guide.open')),
          },
        ],
      ]),
      onclose: leave,
    },
  });

  return close;
};
