// The part behind the app's own "+ Add printer" page. That page lists every
// printer that asks to join and has no place for an extension, so this part
// lets an OctoPrint ask the way a printer does:
//
// 1. While the page is open, the module's program looks for OctoPrints on the
//    network. Each new one is registered, and the page shows it with a code.
// 2. A person approves it there. This part then adds its address to the server,
//    with the rights of that person.
// 3. The program asks OctoPrint for a key. A window says what to do there: a
//    person presses Allow in OctoPrint, the server connects, and the page says so.
// 4. The camera of the OctoPrint is added too, where it has one.
//
// The app loads this file when somebody opens the printer list, and keeps it
// until the page is loaded anew.
import { toast } from '@prusa/connect-ui/primitives';

import { explain } from './allow.js';
import { addCamera, addressOf, callsOf, connectorOf, slugOf, wait } from './shared.js';

const GUIDE = '/printers/add';
const REGISTER = '/p/register';

const LOOK_MS = 500;
const DECISION_MS = 1500;
const SEARCH_AGAIN_MS = 10_000;
// OctoPrint keeps its question open for ten minutes.
const ALLOW_MS = 11 * 60_000;
// How long the server may take to connect once it has a key. It dials again
// after a pause that grows to a minute.
const CONNECT_MS = 100_000;
const MOST_PRINTERS = 500;
const MODEL = 'OctoPrint';
const HINT = 'octoprint-code';

export const guide = (host) => {
  const { client, t, signal } = host;
  const calls = callsOf(host);
  const connector = connectorOf(host);

  const idOf = (one) => `octoprint-${one.unit_uid}`;

  // ── The registration ──────────────────────────────────────────────────

  // register lets an OctoPrint ask to join, as a Prusa printer does over the same
  // address, and answers its code. It needs no rights and gives none.
  const register = async (one) => {
    const answer = await fetch(REGISTER, {
      method: 'POST',
      credentials: 'omit',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        sn: one.address,
        fingerprint: one.unit_uid,
        printer_type: one.model ?? MODEL,
        firmware: one.version ? `OctoPrint ${one.version}` : 'OctoPrint',
      }),
      signal,
    });
    const code = answer.headers.get('Code');
    if (!answer.ok || !code) throw new Error(`HTTP ${answer.status}`);

    return code;
  };

  // decisionOn is 'waiting', 'approved' or 'gone'. The answer to an approval also
  // carries a token for a printer that dials in. An OctoPrint does not, so nobody
  // keeps it.
  const decisionOn = async (code) => {
    const answer = await fetch(REGISTER, { credentials: 'omit', headers: { Code: code }, signal });
    if (answer.status === 200) return 'approved';
    if (answer.status === 404) return 'gone';
    return 'waiting';
  };

  const withdraw = (code) => client.rejectRegistration({ path: { code } }, signal).catch(() => undefined);

  // ── What follows an approval ──────────────────────────────────────────

  const endpointsHere = async () => {
    const { items } = await client.listConnectorEndpoints({}, signal);
    return items ?? [];
  };

  const heldAs = (endpoints, one) =>
    endpoints.find(
      (held) => held.connector === connector && (held.options?.unit_uid === one.unit_uid || held.address === one.address),
    );

  const isAdded = (endpoints, one) => heldAs(endpoints, one) !== undefined;

  // add answers the name of the endpoint.
  const add = async (one) => {
    const endpoints = await endpointsHere();
    const held = heldAs(endpoints, one);
    if (held) return held.name;

    const taken = new Set(endpoints.map((held) => held.name));
    const wanted = slugOf(one.name) || 'octoprint';
    let name = wanted;
    for (let count = 2; taken.has(name); count += 1) name = `${wanted.slice(0, 36)}-${count}`;

    const put = client.putConnectorEndpoint(
      {
        path: { name },
        header: { 'If-None-Match': '*' },
        body: {
          connector,
          address: one.address,
          enabled: true,
          options: {
            unit_uid: one.unit_uid,
            ...(one.model && { model: one.model }),
            ...(one.vendor && { vendor: one.vendor }),
          },
        },
      },
      signal,
    );
    await put.catch(async (problem) => {
      // The same page in another window may have been faster.
      name = heldAs(await endpointsHere(), one)?.name;
      if (!name) throw problem;
    });
    return name;
  };

  const deviceOf = async (one) => {
    const { items } = await client.listDevices({ query: { limit: MOST_PRINTERS } }, signal);
    return (items ?? []).find((device) => device.driver === connector && device.unit_uid === one.unit_uid);
  };

  const until = async (ms, check) => {
    for (const end = Date.now() + ms; !signal.aborted && Date.now() < end; await wait(DECISION_MS)) {
      // A call that got lost is made again.
      const answer = await check().catch(() => undefined);
      if (answer) return answer;
    }
    return undefined;
  };

  // settle brings one approved OctoPrint to the server, and says what a person has
  // to do on the way.
  const settle = async (one) => {
    const id = idOf(one);
    const { name } = one;
    let endpoint;

    try {
      endpoint = await add(one);
      await calls.ask(one.unit_uid, signal);
    } catch (problem) {
      if (signal.aborted) return;
      toast.error(t('octoprint.guide.failed', { name }), {
        id,
        duration: Infinity,
        closeButton: true,
        description: problem instanceof Error ? problem.message : String(problem),
        action: undefined,
      });
      return;
    }

    const remind = () =>
      toast(t('octoprint.guide.allow', { name }), {
        id,
        duration: Infinity,
        description: t('octoprint.guide.allow.note'),
        action: {
          label: t('octoprint.guide.open'),
          onClick: (event) => {
            // The message stays until somebody pressed Allow.
            event.preventDefault();
            window.open(one.address, '_blank', 'noopener');
          },
        },
      });

    // The window is for the person who just approved the printer. Somebody who
    // closes it, or is on another page by now, gets a message instead.
    let close = () => undefined;
    if (window.location.pathname === GUIDE) {
      toast.dismiss(id);
      close = explain(host, { name, address: one.address, onclose: remind });
    } else {
      remind();
    }

    const key = await until(ALLOW_MS, async () => {
      const state = (await calls.keys(signal))[one.unit_uid];
      return state === 'waiting' ? undefined : (state ?? 'none');
    });
    close();
    if (signal.aborted) return;
    if (key !== 'held') {
      toast.error(t('octoprint.guide.refused', { name }), {
        id,
        duration: Infinity,
        closeButton: true,
        description: t(key === 'failed' ? 'octoprint.ask.failed' : 'octoprint.guide.declined'),
        action: {
          label: t('octoprint.guide.again'),
          onClick: (event) => {
            event.preventDefault();
            void settle(one);
          },
        },
      });
      return;
    }

    toast.loading(t('octoprint.guide.connecting', { name }), { id, duration: Infinity, description: '', action: undefined });
    const device = await until(CONNECT_MS, async () => {
      const found = await deviceOf(one);
      return found?.connected ? found : undefined;
    });
    if (signal.aborted) return;
    if (!device) {
      toast.warning(t('octoprint.guide.late', { name }), {
        id, duration: Infinity, closeButton: true, description: t('octoprint.notConnected'),
      });
      return;
    }

    // The server calls a new printer by its identity, which nobody can read. A
    // name somebody gave it since stays.
    if (device.name?.includes(one.unit_uid)) {
      await client.setDeviceName({ path: { device_id: device.id }, body: { name } }, signal).catch(() => undefined);
    }
    toast.success(t('octoprint.guide.done', { name }), { id, duration: 8000 });

    // The camera is an extra: without one the printer is just as connected.
    const cameras = await client.listCameraSettings({}, signal).catch(() => undefined);
    if (!cameras || (cameras.items ?? []).some((camera) => camera.config?.printer === device.id)) return;
    const camera = await addCamera({ client, signal }, { endpoint, printer: device.id, keep: false }).catch(() => 'none');
    if (camera === 'added' && !signal.aborted) {
      toast.success(t('octoprint.guide.done', { name }), { id, duration: 8000, description: t('octoprint.camera.added') });
    }
  };

  // ── One visit of the page ─────────────────────────────────────────────

  // The OctoPrints that wait for a decision, by unit_uid. They are kept, so an
  // approval that comes after the page was loaded anew is not lost.
  // This browser keeps them: the store the app offers a module is not there on
  // every server.
  const stored = `${host.namespace}.guide`;
  const waiting = new Map();
  const keep = (list = [...waiting.values()]) => {
    if (list.length === 0) toast.dismiss(HINT);
    try {
      if (list.length === 0) window.localStorage.removeItem(stored);
      else window.localStorage.setItem(stored, JSON.stringify(list));
    } catch {
      // Without it, an approval only counts while the page stays loaded.
    }
  };
  const kept = () => {
    try {
      const held = JSON.parse(window.localStorage.getItem(stored) ?? '[]');
      return Array.isArray(held) ? held : [];
    } catch {
      return [];
    }
  };

  const follow = async () => {
    for (const one of [...waiting.values()]) {
      const decision = await decisionOn(one.code).catch(() => 'waiting');
      if (decision === 'waiting' || !waiting.delete(one.unit_uid)) continue;
      keep();
      if (decision === 'approved') void settle(one);
    }
  };

  // visit runs from the moment the page opens until left says that it is gone.
  const visit = async (left) => {
    const here = () => !signal.aborted && !left.aborted;
    const gone = new Promise((resolve) => {
      if (left.aborted) resolve();
      left.addEventListener('abort', resolve, { once: true });
    });
    // What this visit showed already. An OctoPrint somebody rejected does not
    // come back until the page is opened again.
    const shown = new Set();
    const messages = new Set();
    const { printer_admission: admission } = await client.getUiSettings({}, signal);

    // offer shows an OctoPrint as a message with a button. Where the server lets
    // every printer in by itself, registering would add it without a question.
    const offer = (one, registers) => {
      const id = idOf(one);
      messages.add(id);
      toast(t('octoprint.guide.found', { name: one.name }), {
        id,
        duration: Infinity,
        closeButton: true,
        description: one.address,
        action: {
          label: t('octoprint.guide.add'),
          onClick: (event) => {
            event.preventDefault();
            messages.delete(id);
            // The registration is what tells the page which printer is joining.
            const told = registers ? register(one).then(decisionOn) : Promise.resolve();
            void told.catch(() => undefined).then(() => settle(one));
          },
        },
      });
    };

    const search = async () => {
      const [found, endpoints] = await Promise.all([calls.search(signal), endpointsHere()]);
      if (!here()) return;

      for (const one of found) {
        if (shown.has(one.unit_uid) || isAdded(endpoints, one) || addressOf(one.address) !== one.address) continue;
        shown.add(one.unit_uid);
        if (admission === 'automatic') {
          offer(one, true);
          continue;
        }
        try {
          const code = await register(one);
          if (!here()) {
            await withdraw(code);
            return;
          }
          waiting.set(one.unit_uid, { ...one, code });
          keep();
          // The page asks to compare the code with the printer's display, and an
          // OctoPrint shows none.
          toast.info(t('octoprint.guide.code'), {
            id: HINT, duration: Infinity, closeButton: true, description: t('octoprint.guide.code.note'),
          });
        } catch {
          // The printers' address may be closed to browsers, such as by a proxy.
          if (here()) offer(one, false);
        }
      }

      const none = 'octoprint-none';
      if (found.length > 0 || endpoints.some((held) => held.connector === connector)) {
        toast.dismiss(none);
      } else if (!messages.has(none)) {
        messages.add(none);
        toast.info(t('octoprint.guide.none'), {
          id: none, duration: 20_000, closeButton: true, description: t('octoprint.guide.none.note'),
        });
      }
    };

    // The two run side by side, so a search never holds a decision back. One that
    // is on its way when the page is left ends by itself and changes nothing.
    const repeat = async (work, pause) => {
      while (here()) {
        // Somebody who may not add printers gets no answer here, and the page
        // stays as it is without this module.
        await Promise.race([work().catch(() => undefined), gone]);
        for (const end = Date.now() + pause; here() && Date.now() < end; ) await wait(LOOK_MS);
      }
    };
    await Promise.all([repeat(search, SEARCH_AGAIN_MS), repeat(follow, DECISION_MS)]);
    if (signal.aborted) return;

    // The page was left. What nobody decided on is taken back, so no request is
    // left over for a printer that never asked by itself.
    for (const id of messages) toast.dismiss(id);
    await follow();
    for (const one of [...waiting.values()]) {
      waiting.delete(one.unit_uid);
      await withdraw(one.code);
    }
    keep();
  };

  // resume finishes what was approved while this file was not loaded.
  const resume = async () => {
    const held = kept();
    const open = [];
    for (const one of held) {
      const decision = await decisionOn(one.code).catch(() => 'waiting');
      if (decision === 'waiting') open.push(one);
      if (decision === 'approved') void settle(one);
    }
    // A visit that began meanwhile keeps its own list.
    if (waiting.size > 0 || open.length === held.length) return;
    keep(open);
  };

  // The app changes the page without telling a module, so its address is looked
  // at. Going away and coming back at once is a new visit.
  let leaving;
  const look = () => {
    if (window.location.pathname === GUIDE) {
      leaving ??= new AbortController();
    } else {
      leaving?.abort();
      leaving = undefined;
    }
  };
  const timer = setInterval(look, LOOK_MS);
  signal.addEventListener('abort', () => clearInterval(timer), { once: true });
  look();

  void (async () => {
    void resume().catch(() => undefined);
    while (!signal.aborted) {
      if (leaving) {
        const left = leaving.signal;
        await visit(left).catch(() => (left.aborted ? undefined : wait(SEARCH_AGAIN_MS)));
      }
      await wait(LOOK_MS);
    }
  })();
};
