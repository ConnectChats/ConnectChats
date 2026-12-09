// Passkey sign-in for the dashboard: runs the WebAuthn ceremonies against /passkey/*.
// Uses the browser's JSON helpers where they exist, and converts by hand where they do not.
(() => {
  const b64u = {
    decode(s) {
      const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (s.length % 4)) % 4));
      return Uint8Array.from(bin, (c) => c.charCodeAt(0)).buffer;
    },
    encode(buf) {
      let bin = "";
      for (const b of new Uint8Array(buf)) bin += String.fromCharCode(b);
      return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
    },
  };

  function creationOptions(o) {
    if (PublicKeyCredential.parseCreationOptionsFromJSON) return PublicKeyCredential.parseCreationOptionsFromJSON(o);
    return {
      ...o,
      challenge: b64u.decode(o.challenge),
      user: { ...o.user, id: b64u.decode(o.user.id) },
      excludeCredentials: (o.excludeCredentials || []).map((c) => ({ ...c, id: b64u.decode(c.id) })),
    };
  }

  function requestOptions(o) {
    if (PublicKeyCredential.parseRequestOptionsFromJSON) return PublicKeyCredential.parseRequestOptionsFromJSON(o);
    return {
      ...o,
      challenge: b64u.decode(o.challenge),
      allowCredentials: (o.allowCredentials || []).map((c) => ({ ...c, id: b64u.decode(c.id) })),
    };
  }

  function credentialJSON(cred) {
    try {
      if (cred.toJSON) return cred.toJSON();
    } catch {}
    const r = cred.response;
    const response = { clientDataJSON: b64u.encode(r.clientDataJSON) };
    if (r.attestationObject) {
      response.attestationObject = b64u.encode(r.attestationObject);
      response.transports = r.getTransports ? r.getTransports() : [];
    }
    if (r.authenticatorData) {
      response.authenticatorData = b64u.encode(r.authenticatorData);
      response.signature = b64u.encode(r.signature);
      if (r.userHandle) response.userHandle = b64u.encode(r.userHandle);
    }
    return {
      id: cred.id,
      rawId: b64u.encode(cred.rawId),
      type: cred.type,
      authenticatorAttachment: cred.authenticatorAttachment,
      clientExtensionResults: cred.getClientExtensionResults(),
      response,
    };
  }

  async function post(path, body) {
    const res = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body || {}) });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || "Something went wrong. Try again.");
    return data;
  }

  function show(form, message) {
    const box = form.querySelector("[data-error]");
    if (!box) return alert(message);
    box.querySelector("span").textContent = message;
    box.hidden = !message;
  }

  async function run(form) {
    const kind = form.dataset.passkey;
    const button = form.querySelector("button");
    show(form, "");
    if (!window.PublicKeyCredential) {
      show(form, "This browser cannot use passkeys. Open the dashboard in a current browser, over https or on localhost.");
      return;
    }
    button.disabled = true;
    try {
      if (kind === "login") {
        const begin = await post("/passkey/login/begin");
        const cred = await navigator.credentials.get({ publicKey: requestOptions(begin.options.publicKey) });
        await post("/passkey/login/finish?ceremony=" + encodeURIComponent(begin.ceremony), credentialJSON(cred));
      } else {
        const token = form.querySelector("[name=token]");
        const begin = await post("/passkey/register/begin", { token: token ? token.value : "" });
        const cred = await navigator.credentials.create({ publicKey: creationOptions(begin.options.publicKey) });
        await post("/passkey/register/finish?ceremony=" + encodeURIComponent(begin.ceremony), credentialJSON(cred));
      }
      location.href = "/";
    } catch (err) {
      const cancelled = err && (err.name === "NotAllowedError" || err.name === "AbortError");
      show(form, cancelled ? "The passkey prompt was closed. Try again when you are ready." : err.message);
      button.disabled = false;
    }
  }

  for (const form of document.querySelectorAll("form[data-passkey]")) {
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      run(form);
    });
  }
})();
