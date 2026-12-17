// Passkeys (WebAuthn) cannot be driven by htmx: the browser API needs binary
// data. This is the only script of the app besides htmx. It never touches the
// DOM beyond showing an error and reads the CSRF token that htmx also uses.
(() => {
  const toBuffer = (text) => {
    const padded = text.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (text.length % 4)) % 4);
    return Uint8Array.from(atob(padded), (c) => c.charCodeAt(0)).buffer;
  };
  const toText = (buffer) =>
    btoa(String.fromCharCode(...new Uint8Array(buffer))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const csrf = () => JSON.parse(document.body.getAttribute('hx-headers'))['X-CSRF-Token'];

  async function post(url, body) {
    const response = await fetch(url, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'X-CSRF-Token': csrf(), 'Content-Type': 'application/json' }, body,
    });
    let data = {};
    try { data = await response.json(); } catch { /* not JSON */ }
    if (!response.ok) throw new Error(data.error || response.statusText);
    return data;
  }

  async function register(button) {
    const options = (await post(button.dataset.begin)).publicKey;
    options.challenge = toBuffer(options.challenge);
    options.user.id = toBuffer(options.user.id);
    (options.excludeCredentials || []).forEach((c) => { c.id = toBuffer(c.id); });
    const credential = await navigator.credentials.create({ publicKey: options });
    const name = document.getElementById('passkey-name').value || 'Passkey';
    const done = await post(button.dataset.finish + '?name=' + encodeURIComponent(name), JSON.stringify({
      id: credential.id, rawId: toText(credential.rawId), type: credential.type,
      response: {
        attestationObject: toText(credential.response.attestationObject),
        clientDataJSON: toText(credential.response.clientDataJSON),
        transports: credential.response.getTransports ? credential.response.getTransports() : [],
      },
      clientExtensionResults: credential.getClientExtensionResults(),
    }));
    location.assign(done.redirect);
  }

  async function login(button) {
    const options = (await post(button.dataset.begin)).publicKey;
    options.challenge = toBuffer(options.challenge);
    (options.allowCredentials || []).forEach((c) => { c.id = toBuffer(c.id); });
    const credential = await navigator.credentials.get({ publicKey: options });
    const response = credential.response;
    const done = await post(button.dataset.finish, JSON.stringify({
      id: credential.id, rawId: toText(credential.rawId), type: credential.type,
      response: {
        authenticatorData: toText(response.authenticatorData),
        clientDataJSON: toText(response.clientDataJSON),
        signature: toText(response.signature),
        userHandle: response.userHandle ? toText(response.userHandle) : null,
      },
      clientExtensionResults: credential.getClientExtensionResults(),
    }));
    location.assign(done.redirect);
  }

  document.addEventListener('click', async (event) => {
    const button = event.target.closest('[data-passkey]');
    if (!button) return;
    event.preventDefault();
    const box = document.getElementById('passkey-error');
    if (box) box.hidden = true;
    try {
      if (!window.PublicKeyCredential) throw new Error('This browser does not support passkeys.');
      // Passkeys belong to one address. Say so instead of letting the browser
      // answer with "invalid domain".
      const origin = button.dataset.origin;
      if (origin && origin !== location.origin) {
        throw new Error('Passkeys only work at ' + origin + ' (you opened ' + location.origin + '). Open the page there and try again.');
      }
      await (button.dataset.passkey === 'register' ? register : login)(button);
    } catch (error) {
      if (box) { box.textContent = error.name === 'NotAllowedError' ? 'The request was cancelled.' : error.name === 'SecurityError' ? 'The browser refused this address for passkeys. Use the address set in DATAHELMSMAN_PUBLIC_URL.' : error.message; box.hidden = false; }
    }
  });
})();
