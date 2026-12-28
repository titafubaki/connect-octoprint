// The page of this module on its settings: it lists the OctoPrints the server
// dials, adds one and removes one. The web app has no form of its own for that.
// The part behind the app's "+ Add printer" is in guide.js, and what the page of a
// printer says is in link.js.
//
// It is plain JavaScript, so nothing has to be compiled. Svelte and the
// components come from the app itself, through its import map.
import { createRawSnippet, mount, unmount } from 'svelte';
import {
  Alert,
  AlertDescription,
  Button,
  Field,
  Input,
} from '@prusa/connect-ui/primitives';

import { explain } from './allow.js';
import { guide } from './guide.js';
import { link } from './link.js';
import { addCamera, addressOf, callsOf, connectorOf, element, slugOf, text, wait } from './shared.js';

const MODELS = [
  { model: 'Ender-3 V2', vendor: 'Creality' },
  { model: 'Ender-3', vendor: 'Creality' },
];

const REFRESH_MS = 3000;
// How long a printer may take to appear. The server dials with a growing pause.
const PATIENCE_MS = 20000;
// How long the server may take once OctoPrint allowed it. The pause between two
// dials grows to a minute.
const DIAL_MS = 75_000;
// The most devices one listing answers.
const MOST_PRINTERS = 500;
// The command that sends G-code as it is. No role on the server gives it, not
// even the administrator's: a person needs a grant that names it.
const GCODE = 'core.command.send_gcode';

export default (host) => {
  const connector = connectorOf(host);
  const calls = callsOf(host);
  const { client, t } = host;

  guide(host);

  host.register.deviceHeader('link', link(host));

  for (const key of ['auto_connect', 'poll_interval', 'timeout']) {
    host.describeSetting?.(key, { title: t(`octoprint.setting.${key}`) });
  }

  const page = createRawSnippet(() => ({
    render: () => '<section></section>',
    setup: (root) => {
      Object.assign(root.style, { display: 'grid', gap: '1.25rem', maxWidth: '40rem' });

      const gone = new AbortController();
      const mounted = new Map();

      // draw puts a component into a slot, in place of what is in it.
      const draw = (slot, component, props) => {
        clear(slot);
        mounted.set(slot, mount(component, { target: slot, props }));
      };
      const clear = (slot) => {
        const held = mounted.get(slot);
        mounted.delete(slot);
        if (held) void unmount(held);
        slot.replaceChildren();
      };

      const list = element('ul', { display: 'grid', gap: '0.5rem', listStyle: 'none', margin: 0, padding: 0 });
      const notice = element('div', {});
      const form = element('form', { display: 'grid', gap: '1rem' });
      notice.setAttribute('role', 'status');

      const tell = (message, variant = 'default') => {
        clear(notice);
        if (message) {
          draw(notice, Alert, {
            variant,
            children: createRawSnippet(() => ({
              render: () => '<div style="grid-column: 1 / -1"></div>',
              setup: (node) => {
                const body = mount(AlertDescription, { target: node, props: { children: text(message) } });
                return () => void unmount(body);
              },
            })),
          });
        }
      };
      const fail = (problem) => {
        if (gone.signal.aborted) return;
        tell(problem instanceof Error ? problem.message : String(problem), 'destructive');
      };

      // ── The settings of this module ─────────────────────────────────────
      const self = { kind: 'driver', name: connector };
      const unitOf = (endpoint) => endpoint.options?.unit_uid;

      // A restart of this module makes the server dial every OctoPrint again at
      // once. They come back within seconds, and their prints run on in OctoPrint.
      const restart = () => client.restartResource({ path: self }, gone.signal);

      // ── The list ────────────────────────────────────────────────────────
      let slots = [];
      let drawn = '';

      const button = (into, label, onclick, props = {}) => {
        const slot = element('div', {});
        into.append(slot);
        slots.push(slot);
        draw(slot, Button, { variant: 'secondary', size: 'sm', ...props, children: text(t(label)), onclick });
        return slot;
      };

      // act runs one thing a person asked for, says how it ended and reads the
      // list again.
      const act = (work, done) => {
        tell();
        return work()
          .then((message) => tell(...[message ?? t(done)].flat()))
          .catch(fail)
          .finally(() => read().catch(fail));
      };

      // drawList draws only what changed, so a refresh does not take back the
      // question under a pressed Remove.
      const drawList = (items) => {
        const state = JSON.stringify(items);
        if (state === drawn) return;
        drawn = state;

        for (const slot of slots) clear(slot);
        slots = [];
        list.replaceChildren();

        if (items.length === 0) {
          list.append(element('li', { color: 'var(--color-muted-foreground)' }, t('octoprint.list.empty')));
          return;
        }

        for (const item of items) {
          const { endpoint, printer, key, camera } = item;
          const unit = unitOf(endpoint);
          const row = element('li', {
            display: 'grid', gap: '0.75rem', padding: '0.75rem',
            border: '1px solid var(--color-border)', borderRadius: '0.375rem',
          });
          const words = element('div', { minWidth: 0 });
          const buttons = element('div', { display: 'flex', flexWrap: 'wrap', gap: '0.5rem' });
          const title = element(printer ? 'a' : 'div', { fontWeight: 600, overflowWrap: 'anywhere' });
          title.textContent = printer?.name ?? endpoint.name;
          if (printer) title.href = `/printers/${encodeURIComponent(printer.id)}`;

          const quiet = { color: 'var(--color-muted-foreground)', fontSize: '0.875rem', overflowWrap: 'anywhere' };
          words.append(
            title,
            element('div', quiet, endpoint.address),
          );
          const connected = printer?.connected && key !== 'waiting';
          const apart = connected && item.link && item.link !== 'up';
          const state = element('div', { ...quiet, color: `var(--${connected && !apart ? 'success' : 'warning'}-text)` });
          if (key === 'waiting') {
            // The question stands in OctoPrint, so this leads there.
            const there = element('a', { textDecoration: 'underline' }, t('octoprint.guide.open'));
            Object.assign(there, { href: endpoint.address, target: '_blank', rel: 'noopener noreferrer' });
            state.append(t('octoprint.ask.waiting'), ' ', there);
          } else if (apart) {
            state.textContent = t(`octoprint.link.${item.link}`);
          } else if (connected) {
            state.textContent = t('octoprint.list.connected');
          } else if (item.soon) {
            state.textContent = t('octoprint.list.soon');
          } else {
            state.textContent = t(key === 'held' ? 'octoprint.list.away' : `octoprint.ask.${key}`);
          }
          words.append(state);
          if (printer?.stale) {
            words.append(element('div', { ...quiet, color: 'var(--warning-text)' }, t('octoprint.list.stale')));
          }

          row.append(words, buttons);
          list.append(row);

          if (unit && !connected && key !== 'waiting' && !item.soon) {
            const ask = async () => {
              await calls.ask(unit, gone.signal);
              // One that never connected has no name yet.
              if (!printer) awaited ??= { endpoint: endpoint.name, name: endpoint.name, until: Date.now() + PATIENCE_MS };
              explainFor(unit, printer?.name ?? endpoint.name, endpoint.address);
            };
            button(buttons, 'octoprint.ask', () => act(ask, 'octoprint.asked'), { variant: 'default' });
          }
          if (apart && ['apart', 'failed'].includes(item.link)) {
            button(buttons, 'octoprint.link.connect', () =>
              act(() => calls.connect(unit, gone.signal).then(() => t('octoprint.link.connecting'))), { variant: 'default' });
          }
          if (printer?.connected && !camera) {
            button(buttons, 'octoprint.camera.add', () => act(() => cameraOf(endpoint, printer, true)));
          }

          if (printer?.gcode === 'refused') {
            const ask = button(buttons, 'octoprint.gcode.allow', () => {
              // The first press says what it means, the second one does it.
              tell(t('octoprint.gcode.warning'), 'warning');
              draw(ask, Button, {
                variant: 'default',
                size: 'sm',
                children: text(t('octoprint.gcode.sure')),
                onclick: () => act(() => allowGCode(printer), 'octoprint.gcode.allowed'),
              });
            });
          }
          if (printer?.gcode === 'granted') {
            button(buttons, 'octoprint.gcode.stop', () => act(() => stopGCode(printer), 'octoprint.gcode.stopped'));
          }

          const slot = button(buttons, 'octoprint.remove', () => {
            // The first press asks, the second one removes.
            draw(slot, Button, {
              variant: 'destructive',
              size: 'sm',
              children: text(t('octoprint.remove.sure')),
              onclick: () => act(() => remove(item), 'octoprint.removed'),
            });
          });
        }
      };

      // ── The right to send G-code ────────────────────────────────────────

      // On a server without sign-in everybody owns the printers and this never
      // shows. With sign-in an administrator may give the right, to themselves too.
      let me;
      const verbGrants = new Map();

      const allowGCode = async (printer) => {
        me ??= (await client.getPrincipal({}, gone.signal)).principal;
        await client.writeDeviceVerbGrant(
          { path: { object_id: printer.id }, body: { subject: me, verb: GCODE } },
          gone.signal,
        );
        verbGrants.delete(printer.id);
      };

      const stopGCode = async (printer) => {
        await client.withdrawDeviceVerbGrant(
          { path: { object_id: printer.id }, query: { subject: me, verb: GCODE } },
          gone.signal,
        );
        verbGrants.delete(printer.id);
      };

      // gcodeOf is 'refused' or 'granted' where a button can change it, and
      // nothing where it cannot. The grants are read once for each answer.
      const gcodeOf = async (device) => {
        if (!device.connected || !device.actions?.includes('administer')) return undefined;
        if (!device.capabilities?.includes(GCODE)) return undefined;
        const may = Boolean(device.verbs?.includes(GCODE));
        if (!may) {
          verbGrants.delete(device.id);
          return 'refused';
        }
        if (!verbGrants.has(device.id)) {
          me ??= (await client.getPrincipal({}, gone.signal)).principal;
          const held = await client.listDeviceVerbGrants({ path: { object_id: device.id } }, gone.signal);
          verbGrants.set(device.id, (held.items ?? []).some((row) => row.subject === me && row.verb === GCODE));
        }
        return verbGrants.get(device.id) ? 'granted' : undefined;
      };

      // ── The camera ──────────────────────────────────────────────────────

      // cameraOf adds the camera of one printer. One a person asked for stays, even
      // when it shows nothing yet.
      const cameraOf = async (endpoint, printer, keep) => {
        const ended = await addCamera(
          { client, signal: gone.signal }, { endpoint: endpoint.name, printer: printer.id, keep },
        );
        return [t(`octoprint.camera.${ended}`), ended === 'added' ? 'success' : 'warning'];
      };

      // A server up to 0.1.0-beta.4 stops dialling a removed address and leaves
      // the open session running, so the printer would stay connected until the
      // next restart. A restart of this module ends it.
      const remove = async ({ endpoint }) => {
        await client.deleteConnectorEndpoint(
          { path: { name: endpoint.name }, header: { 'If-Match': `"${endpoint.version}"` } },
          gone.signal,
        );
        if (awaited?.endpoint === endpoint.name) awaited = undefined;
        if (unitOf(endpoint)) await calls.forget(unitOf(endpoint), gone.signal);
        await restart();
      };

      // How it stands with the keys OctoPrints were asked for, and between them and
      // their printers, by unit_uid.
      let states = {};
      let links = {};
      // When OctoPrint allowed the access, for the ones that did while this page
      // is open.
      const allowed = new Map();

      // The window about the open question in OctoPrint, while there is one.
      let explained;
      const stopExplaining = () => {
        explained?.close();
        explained = undefined;
      };
      const explainFor = (unit, name, address) => {
        stopExplaining();
        explained = { unit, close: explain(host, { name, address }) };
        states = { ...states, [unit]: 'waiting' };
      };

      // The printer just added: what it is to be called, and until when a
      // missing connection is only slow.
      let awaited;

      const read = async () => {
        const [endpoints, printers, cameras, keys, linked] = await Promise.all([
          client.listConnectorEndpoints({}, gone.signal),
          client.listDevices({ query: { limit: MOST_PRINTERS, retired: 'include' } }, gone.signal),
          client.listCameraSettings({}, gone.signal),
          // The program does not answer while it restarts.
          calls.keys(gone.signal).catch(() => undefined),
          calls.links(gone.signal).catch(() => undefined),
        ]);
        if (keys) {
          for (const [unit, state] of Object.entries(keys)) {
            if (state === 'held' && states[unit] === 'waiting') allowed.set(unit, Date.now());
          }
          states = keys;
        }
        if (linked) links = linked.links;
        if (explained && states[explained.unit] !== 'waiting') {
          stopExplaining();
          tell();
        }
        const items = await Promise.all((endpoints.items ?? [])
          .filter((endpoint) => endpoint.connector === connector)
          .map(async (endpoint) => {
            const found = (printers.items ?? []).find(
              (device) => device.driver === connector && device.unit_uid === endpoint.options?.unit_uid,
            );

            return {
              endpoint,
              printer: found && {
                id: found.id,
                name: found.name,
                connected: found.connected,
                gcode: await gcodeOf(found).catch(() => undefined),
                // The server reads what a driver can do when it starts itself.
                // After an update on the Extensions page it still knows the old
                // version, which could not move the axes.
                stale: found.connected && !found.capabilities?.includes(GCODE),
              },
              key: states[unitOf(endpoint)] ?? 'none',
              soon: !found?.connected && Date.now() - (allowed.get(unitOf(endpoint)) ?? 0) < DIAL_MS,
              link: links[unitOf(endpoint)],
              camera: (cameras.items ?? []).some((camera) => found && camera.config?.printer === found.id),
            };
          }));

        const joined = awaited && items.find(({ endpoint }) => endpoint.name === awaited.endpoint);
        const arrived = joined?.printer;
        if (arrived?.connected) {
          const { name } = awaited;
          awaited = undefined;
          await client.setDeviceName({ path: { device_id: arrived.id }, body: { name } }, gone.signal);
          arrived.name = name;
          tell(t('octoprint.connected'), 'success');
          // The camera comes along, where OctoPrint has one that shows something.
          if (!joined.camera) {
            void cameraOf(joined.endpoint, arrived, false)
              .then(([message, variant]) => variant === 'success' && tell(message, variant))
              .catch(() => undefined);
          }
        } else if (awaited && items.some(({ endpoint, key }) => endpoint.name === awaited.endpoint && key === 'waiting')) {
          // The server is not slow here, a person is.
          awaited.until = Date.now() + PATIENCE_MS;
        } else if (awaited && !awaited.late && Date.now() > awaited.until) {
          // It is still waited for: an OctoPrint that is switched on
          // later connects it, and then it gets its name.
          awaited.late = true;
          tell(t('octoprint.notConnected'), 'warning');
        }

        drawList(items);
      };

      // The list follows the printers while the page is open.
      const follow = async () => {
        while (!gone.signal.aborted) {
          await read().catch(fail);
          await wait(REFRESH_MS);
        }
      };

      // ── The form ────────────────────────────────────────────────────────
      const fields = {
        name: { value: '', props: { placeholder: 'Ender 3 V2', autocomplete: 'off' } },
        address: {
          value: '',
          props: { placeholder: 'http://192.168.1.50', autocomplete: 'off', inputmode: 'url', spellcheck: false },
        },
        model: { value: MODELS[0].model, props: { list: 'octoprint-models', autocomplete: 'off' } },
      };

      const drawField = (key, error) => {
        const field = fields[key];
        draw(field.slot, Field, {
          label: t(`octoprint.add.${key}`),
          description: t(`octoprint.add.${key}.note`),
          ...(error && { error: t(error) }),
          control: Input,
          controlProps: {
            ...field.props,
            name: `octoprint-${key}`,
            value: field.value,
            oninput: (event) => {
              field.value = event.currentTarget.value;
            },
          },
        });
      };

      const models = element('datalist', {});
      models.id = 'octoprint-models';
      for (const { model } of MODELS) {
        const option = document.createElement('option');
        option.value = model;
        models.append(option);
      }

      form.append(element('h3', { fontWeight: 600, margin: 0 }, t('octoprint.add.heading')));
      for (const key of Object.keys(fields)) {
        fields[key].slot = element('div', {});
        form.append(fields[key].slot);
        drawField(key);
      }

      const submit = element('div', {});
      const drawSubmit = (pending) =>
        draw(submit, Button, { type: 'submit', pending, children: text(t('octoprint.add.action')) });
      drawSubmit(false);
      form.append(models, submit);

      form.addEventListener('submit', async (event) => {
        event.preventDefault();
        tell();

        const name = slugOf(fields.name.value);
        const address = addressOf(fields.address.value);
        drawField('name', name === '' && 'octoprint.add.name.missing');
        drawField('address', address === undefined && 'octoprint.add.address.wrong');
        if (name === '' || address === undefined) return;

        const model = fields.model.value.trim();
        const vendor = MODELS.find((known) => known.model === model)?.vendor;

        const unit = `octoprint:${name}`;
        const called = fields.name.value.trim();

        drawSubmit(true);
        try {
          await client.putConnectorEndpoint(
            {
              path: { name },
              header: { 'If-None-Match': '*' },
              body: {
                connector,
                address,
                enabled: true,
                // unit_uid keeps the printer the same one when its address
                // changes: remove it and add it again under the same name.
                options: { unit_uid: unit, ...(model && { model }), ...(vendor && { vendor }) },
              },
            },
            gone.signal,
          );
          awaited = { endpoint: name, name: called, until: Date.now() + PATIENCE_MS };
          fields.name.value = '';
          fields.address.value = '';
          drawField('name');
          drawField('address');
          await calls.ask(unit, gone.signal);
          explainFor(unit, called, address);
          tell(t('octoprint.asked'));
          await read();
        } catch (problem) {
          fail(problem);
        } finally {
          if (!gone.signal.aborted) drawSubmit(false);
        }
      });

      const credit = element('p', { margin: 0, color: 'var(--color-muted-foreground)', fontSize: '0.75rem' });
      const mark = element('a', { color: 'inherit', textDecoration: 'underline' }, t('octoprint.mark'));
      Object.assign(mark, { href: 'https://octoprint.org', target: '_blank', rel: 'noopener noreferrer' });
      credit.append(t('octoprint.built'), ' ', mark);

      root.append(
        element('p', { margin: 0 }, t('octoprint.about')),
        list,
        notice,
        form,
        credit,
      );
      void follow();

      return () => {
        gone.abort();
        stopExplaining();
        for (const slot of [...mounted.keys()]) clear(slot);
      };
    },
  }));

  host.register.settings('printers', page);
};
