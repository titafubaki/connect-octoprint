// What the page on the settings and the part behind "+ Add printer" both use.
import { createRawSnippet } from 'svelte';

// text is a line of words as the content of a component.
export const text = (value) =>
  createRawSnippet(() => ({
    render: () => '<span></span>',
    setup: (node) => {
      node.textContent = value;
    },
  }));

// element makes one element with its style and its words.
export const element = (tag, style, content) => {
  const node = document.createElement(tag);
  Object.assign(node.style, style);
  if (content !== undefined) node.textContent = content;
  return node;
};

export const wait = (ms) =>
  new Promise((resolve) => {
    setTimeout(resolve, ms);
  });

// slugOf turns a name into the name of an endpoint. That is part of its address
// in the API, so it is kept to letters, digits and dashes.
export const slugOf = (name) =>
  name
    .toLowerCase()
    .replaceAll('ä', 'ae')
    .replaceAll('ö', 'oe')
    .replaceAll('ü', 'ue')
    .replaceAll('ß', 'ss')
    .normalize('NFKD')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40)
    .replace(/-+$/, '');

// addressOf answers undefined for what is not the address of a web server. The
// API shows an address to everybody who may look at printers, so one with a
// password in it is refused.
export const addressOf = (typed) => {
  const trimmed = typed.trim();
  if (trimmed === '') return undefined;

  try {
    const url = new URL(/^[a-z]+:\/\//i.test(trimmed) ? trimmed : `http://${trimmed}`);
    if (!['http:', 'https:'].includes(url.protocol)) return undefined;
    if (url.username !== '' || url.password !== '') return undefined;

    return url.origin + url.pathname.replace(/\/+$/, '');
  } catch {
    return undefined;
  }
};

// connectorOf is the name this module is installed under, which its endpoints
// name as their connector.
export const connectorOf = (host) => host.self.slice(host.self.indexOf(':') + 1);

// callsOf are the calls this module's own program answers (openapi.json).
export const callsOf = ({ client, namespace }) => {
  const call = (id, method, path, body, signal) =>
    client.transport.call(
      {
        id,
        method,
        path: `/api/v1/modules/${namespace}${path}`,
        response: 'json',
        anonymous: false,
        ...(body && { body: 'application/json' }),
      },
      body ? { body } : {},
      signal,
    );

  return {
    search: (signal) => call('search-octoprints', 'POST', '/search', undefined, signal).then(({ found }) => found),
    keys: (signal) => call('list-octoprint-keys', 'GET', '/keys', undefined, signal).then(({ keys }) => keys),
    ask: (unit, signal) => call('ask-octoprint', 'POST', '/ask', { unit_uid: unit }, signal),
    forget: (unit, signal) => call('forget-octoprint-key', 'POST', '/forget', { unit_uid: unit }, signal),
    links: (signal) => call('list-octoprint-links', 'GET', '/links', undefined, signal),
    connect: (unit, signal) => call('connect-octoprint', 'POST', '/connect', { unit_uid: unit }, signal),
  };
};

// ── The camera ────────────────────────────────────────────────────────────

// The longest name of a camera.
const CAMERA_NAME_LENGTH = 63;
// How often a new camera is asked for its first picture, and the gap between.
const FIRST_PICTURE_TRIES = 5;
const FIRST_PICTURE_GAP_MS = 1500;

const hasPicture = async (client, camera, signal) => {
  for (let tried = 0; tried < FIRST_PICTURE_TRIES; tried += 1) {
    await wait(FIRST_PICTURE_GAP_MS);
    try {
      const answer = await client.getCameraSnapshot({ path: { camera } }, signal);
      await answer.body?.cancel();
      if (answer.status === 200) return true;
    } catch {
      // The camera may still be starting.
    }
  }
  return false;
};

// addCamera asks the driver where OctoPrint's camera is and declares it as a
// camera of the server, which then reads it itself. It answers 'added', 'none'
// for an OctoPrint that names no camera, or 'dark' for one without a picture.
//
// An OctoPi names a camera whether one is plugged in or not. So one that nobody
// asked for by name goes away again when it shows nothing (keep: false).
export const addCamera = async ({ client, signal }, { endpoint, printer, keep }) => {
  const result = await client.sendDeviceCommand(
    { path: { device_id: printer }, body: { verb: 'core.command.send_state_info' } },
    signal,
  );
  const found = (what) => new RegExp(`^${what}: (.+)$`, 'm').exec(result.answer ?? '')?.[1];
  const stream = found('Camera stream');
  const still = found('Camera still');
  if (!stream && !still) return 'none';

  const camera = `${endpoint}-camera`.slice(0, CAMERA_NAME_LENGTH);
  await client.putCamera(
    {
      path: { camera },
      header: { 'If-None-Match': '*' },
      body: {
        type: 'generic',
        config: { printer, ...(still && { snapshot_url: still }), ...(stream && { stream_url: stream }) },
      },
    },
    signal,
  );
  if (await hasPicture(client, camera, signal)) return 'added';

  if (!keep) {
    const { items } = await client.listCameraSettings({}, signal);
    const made = (items ?? []).find((one) => one.name === camera);
    if (made) {
      await client.deleteCamera({ path: { camera }, header: { 'If-Match': `"${made.version}"` } }, signal);
    }
  }
  return 'dark';
};
