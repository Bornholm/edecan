// app.js — JavaScript applicatif d'edecán, embarqué dans le binaire
// (cf. internal/http/static/embed.go) et chargé après htmx (voir base.templ).
//
// Tout le code est rangé sous le namespace `window.edc` et organisé en modules
// (stream, copy, share, autoscroll…) branchés à l'initialisation. Les
// gestionnaires d'événements utilisent la délégation sur `document` afin de
// rester valides après les remplacements de DOM opérés par htmx (un listener
// posé sur un nœud remplacé serait perdu au premier swap).
(function () {
  "use strict";

  window.edc = window.edc || {};

  // register enregistre un module nommé et l'initialise une fois le DOM prêt.
  // Chaque module expose au minimum une fonction init() idempotente.
  const modules = [];
  window.edc.register = function (name, module) {
    window.edc[name] = module;
    modules.push(module);
  };

  // onContent exécute fn sur le contenu principal de la page, au chargement puis
  // après chaque changement de conversation, qui le remplace sans recharger la
  // page (cf. module navigation).
  window.edc.onContent = function (fn) {
    fn();
    document.body.addEventListener("htmx:afterSwap", function (evt) {
      if (evt.target.id === "edc-content") {
        fn();
      }
    });
  };

  function init() {
    for (const module of modules) {
      if (typeof module.init === "function") {
        module.init();
      }
    }
  }

  function scheduleInit() {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", init);
    } else {
      init();
    }
  }

  // Chargé en `defer`, ce bloc s'exécute avant les IIFE des modules situés plus
  // bas dans le fichier — `modules` est donc encore vide ici. On diffère
  // l'amorçage en microtâche : elle s'exécute après l'enregistrement
  // synchrone de tous les modules, sans quoi aucun ne serait initialisé.
  Promise.resolve().then(scheduleInit);
})();

// ── Module stream : chronomètre d'appel d'outil ──────────────────────────────
//
// Quand la zone de statut affiche un appel d'outil en cours (fragment portant
// data-edc-timer, cf. page.AssistantStreamStatus), on incrémente localement un
// compteur « · depuis N s » dans data-edc-elapsed. Cela prouve visuellement que
// la génération avance même pendant un long appel d'outil, sans dépendre du
// réseau (le serveur, lui, n'émet que des keep-alive pendant ce temps mort).
//
// Le chrono est piloté par htmx:afterSwap : l'extension SSE remplace le contenu
// de la zone de statut à chaque event « status » via api.swap, qui déclenche
// cet événement. Un statut sans data-edc-timer (réflexion, rédaction, analyse)
// arrête le chrono.
(function () {
  "use strict";

  let timerId = null;

  function stop() {
    if (timerId !== null) {
      window.clearInterval(timerId);
      timerId = null;
    }
  }

  function start(elapsedEl) {
    stop();
    const started = Date.now();
    const tick = function () {
      const s = Math.floor((Date.now() - started) / 1000);
      elapsedEl.textContent = " · depuis " + s + " s";
    };
    tick();
    timerId = window.setInterval(tick, 1000);
  }

  function onAfterSwap(evt) {
    const target = evt.target;
    if (
      !target ||
      !target.classList ||
      !target.classList.contains("edc-stream-status")
    ) {
      return;
    }
    const elapsed = target.querySelector("[data-edc-timer] [data-edc-elapsed]");
    if (elapsed) {
      start(elapsed);
    } else {
      stop();
    }
  }

  window.edc.register("stream", {
    init: function () {
      document.body.addEventListener("htmx:afterSwap", onAfterSwap);
      // Fin de flux (event SSE « done ») : couper tout chrono résiduel.
      document.body.addEventListener("htmx:sseClose", stop);
      window.edc.onContent(stop);
    },
  });
})();

// ── Module composer : blocage pendant la génération ──────────────────────────
//
// Un seul flux de génération peut être actif par session côté UI. On désactive
// donc le composer (zone de saisie + bouton d'envoi) dès l'envoi d'un message
// ou l'ouverture d'un flux SSE, et on le rouvre à la fermeture du flux (succès
// comme erreur) — ce qui empêche tout double envoi.
(function () {
  "use strict";

  function composer() {
    return document.querySelector(".edc-chat__composer");
  }

  function lock() {
    const form = composer();
    if (!form) {
      return;
    }
    const input = form.querySelector(".edc-chat__composer-input");
    const send = form.querySelector(".edc-chat__composer-send");
    if (input) {
      if (input.dataset.edcPlaceholder === undefined) {
        input.dataset.edcPlaceholder = input.getAttribute("placeholder") || "";
      }
      input.setAttribute("placeholder", "L'agent répond…");
      input.disabled = true;
    }
    if (send) {
      send.disabled = true;
    }
    form.classList.add("edc-chat__composer--busy");
  }

  function unlock() {
    const form = composer();
    if (!form) {
      return;
    }
    const input = form.querySelector(".edc-chat__composer-input");
    const send = form.querySelector(".edc-chat__composer-send");
    if (input) {
      input.disabled = false;
      if (input.dataset.edcPlaceholder !== undefined) {
        input.setAttribute("placeholder", input.dataset.edcPlaceholder);
      }
    }
    if (send) {
      send.disabled = false;
    }
    form.classList.remove("edc-chat__composer--busy");
  }

  function isComposer(el) {
    return el && el.matches && el.matches(".edc-chat__composer");
  }

  // Sur un clavier virtuel, Entrée sert à passer à la ligne : l'envoi n'y passe
  // que par le bouton. Le test porte sur l'absence de pointeur grossier plutôt
  // que sur la présence d'un pointeur fin, afin que le raccourci reste actif
  // par défaut si le navigateur ne renseigne aucune de ces caractéristiques.
  function hasKeyboard() {
    return !window.matchMedia || !window.matchMedia("(pointer: coarse)").matches;
  }

  window.edc.register("composer", {
    init: function () {
      window.edc.onContent(function () {
        const input = document.querySelector(".edc-chat__composer-input");
        if (input && hasKeyboard() && input.dataset.edcPlaceholderWide) {
          input.setAttribute("placeholder", input.dataset.edcPlaceholderWide);
        }
      });
      document.addEventListener("keydown", function (evt) {
        if (
          evt.key !== "Enter" ||
          evt.shiftKey ||
          !hasKeyboard() ||
          !evt.target.matches ||
          !evt.target.matches(".edc-chat__composer-input")
        ) {
          return;
        }
        const form = evt.target.closest("form");
        if (form) {
          evt.preventDefault();
          form.requestSubmit();
        }
      });
      // Envoi du message : blocage immédiat (avant même l'ouverture du flux).
      document.body.addEventListener("htmx:beforeRequest", function (evt) {
        if (isComposer(evt.target)) {
          lock();
        }
      });
      // La saisie n'est vidée que si le message est parti. Sinon (réseau, 4xx/5xx,
      // pièces jointes refusées), rien ne streamera : on la rouvre telle quelle.
      document.body.addEventListener("htmx:afterRequest", function (evt) {
        // Les événements htmx bouillonnent : le bouton d'arrêt vit dans ce
        // formulaire et ne doit pas le vider.
        if (!isComposer(evt.target)) {
          return;
        }
        if (evt.detail.successful && evt.detail.xhr.getResponseHeader("X-Edc-Sent")) {
          evt.target.reset();
        } else {
          unlock();
        }
      });
      // Ouverture d'un flux (message initial ou « Réessayer ») : (re)blocage.
      document.body.addEventListener("htmx:sseOpen", lock);
      // Fin de flux (« done » succès ou erreur) : réouverture.
      document.body.addEventListener("htmx:sseClose", unlock);
      // Abandon après échecs de reconnexion (cf. module reconnect).
      document.body.addEventListener("edc:stream-abort", unlock);
    },
  });
})();

// ── Module autoscroll : suivi intelligent du bas de conversation ─────────────
//
// Tant que l'utilisateur est au bas de la conversation, on colle au dernier
// message à chaque nouveau contenu (streaming). S'il a remonté l'historique, on
// ne force pas le défilement : un bouton flottant « Nouveaux messages » lui
// permet de revenir en bas à la demande.
(function () {
  "use strict";

  const THRESHOLD = 80; // px de tolérance pour considérer « en bas »
  let scroller = null;
  let button = null;
  let observer = null;
  // stick mémorise l'intention de l'utilisateur : suivre le bas de la
  // conversation. Il est mis à jour sur ses défilements, JAMAIS recalculé après
  // une mutation — car l'ajout d'un token éloigne le bas et ferait croire à
  // tort qu'il a remonté l'historique.
  let stick = true;

  function atBottom() {
    return (
      scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <
      THRESHOLD
    );
  }

  function toBottom() {
    scroller.scrollTop = scroller.scrollHeight;
  }

  function showButton(show) {
    if (button) {
      button.classList.toggle("edc-scroll-bottom--visible", show);
    }
  }

  function onMutation() {
    if (stick) {
      toBottom();
      showButton(false);
    } else {
      showButton(true);
    }
  }

  function mount() {
    if (observer) {
      observer.disconnect();
      observer = null;
    }
    stick = true;
    scroller = document.querySelector(".edc-chat__messages");
    const messages = document.getElementById("messages");
    if (!scroller || !messages) {
      return;
    }

    button = document.createElement("button");
    button.type = "button";
    button.className = "edc-scroll-bottom";
    button.setAttribute("aria-label", "Aller au dernier message");
    button.innerHTML =
      '<svg width="14" height="14" viewBox="0 0 24 24" fill="none"' +
      ' stroke="currentColor" stroke-width="2" stroke-linecap="round"' +
      ' stroke-linejoin="round" aria-hidden="true">' +
      '<path d="M12 5v14M19 12l-7 7-7-7"></path></svg>' +
      "<span>Nouveaux messages</span>";
    button.addEventListener("click", function () {
      stick = true;
      toBottom();
      showButton(false);
    });
    scroller.appendChild(button);

    // Au chargement : afficher d'emblée le dernier message.
    toBottom();

    observer = new MutationObserver(onMutation);
    observer.observe(messages, {
      childList: true,
      subtree: true,
      characterData: true,
    });

    // Le défilement de l'utilisateur (re)définit l'intention : collé au bas =
    // on suit, remonté = on s'arrête. Un scroll programmatique (toBottom) se
    // termine en bas, donc préserve stick=true.
    scroller.addEventListener("scroll", function () {
      stick = atBottom();
      if (stick) {
        showButton(false);
      }
    });
  }

  window.edc.register("autoscroll", {
    init: function () {
      window.edc.onContent(mount);
    },
  });
})();

// ── Module copy : copier un message au format Markdown ───────────────────────
//
// Chaque message expose sa source Markdown brute dans un <template> non rendu
// (cf. component.ChatMessage). Le bouton « Copier » place cette source dans le
// presse-papier — l'utilisateur récupère le Markdown d'origine (titres, listes,
// tables GFM), pas le HTML rendu.
(function () {
  "use strict";

  // copyText copie via l'API Clipboard (contexte sécurisé : HTTPS/localhost),
  // avec repli sur une textarea temporaire + execCommand sinon.
  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "absolute";
      ta.style.left = "-9999px";
      document.body.appendChild(ta);
      ta.select();
      let ok = false;
      try {
        ok = document.execCommand("copy");
      } catch (e) {
        ok = false;
      }
      document.body.removeChild(ta);
      if (ok) {
        resolve();
      } else {
        reject(new Error("copie impossible"));
      }
    });
  }

  // feedback affiche brièvement le résultat dans le libellé du bouton, puis
  // restaure le texte d'origine.
  function feedback(btn, text) {
    const label = btn.querySelector(".edc-message__action-text");
    if (!label) {
      return;
    }
    if (btn._edcRevert) {
      window.clearTimeout(btn._edcRevert);
    } else {
      btn.dataset.edcLabel = label.textContent;
    }
    label.textContent = text;
    btn.classList.add("edc-message__action--done");
    btn._edcRevert = window.setTimeout(function () {
      label.textContent = btn.dataset.edcLabel || "Copier";
      btn.classList.remove("edc-message__action--done");
      btn._edcRevert = null;
    }, 2000);
  }

  window.edc.register("copy", {
    init: function () {
      document.body.addEventListener("click", function (evt) {
        const btn = evt.target.closest("[data-edc-copy]");
        if (!btn) {
          return;
        }
        // Deux sources possibles : un texte littéral porté par data-edc-copy-text
        // (ex. lien de partage), ou — à défaut — la source Markdown du message
        // exposée dans le <template> voisin.
        let source;
        if (btn.dataset.edcCopyText != null) {
          source = btn.dataset.edcCopyText;
        } else {
          const msg = btn.closest(".edc-message");
          const tpl = msg && msg.querySelector(".edc-message__source");
          if (!tpl) {
            return;
          }
          // Le navigateur décode le contenu échappé du <template> ; textContent
          // restitue donc le Markdown d'origine.
          source = tpl.content ? tpl.content.textContent : tpl.textContent;
        }
        copyText(source).then(
          function () {
            feedback(btn, "Copié !");
          },
          function () {
            feedback(btn, "Échec");
          }
        );
      });
    },
  });
})();

// ── Module rail : tiroir latéral sur petit écran ─────────────────────────────
//
// Sous le point de rupture mobile, le rail (marque, projet, navigation, liste
// contextuelle, utilisateur) sort du flux : il devient un tiroir hors-écran
// ouvert par le bouton de la barre supérieure (cf. layout.Shell). Tout est
// piloté par la classe `edc-app--rail-open` posée sur `.edc-app` — le CSS gère
// la translation et le voile ; ce module ne fait qu'ouvrir/fermer.
//
// Le rail appartient à la coquille, jamais remplacée par htmx : les
// gestionnaires sont malgré tout posés en délégation sur `document` pour rester
// valides si un fragment recompose la liste contextuelle.
(function () {
  "use strict";

  const OPEN_CLASS = "edc-app--rail-open";
  // Doit rester aligné sur la media query du CSS (components.css §Responsive).
  const DESKTOP = "(min-width: 861px)";

  function app() {
    return document.querySelector(".edc-app");
  }

  function isOpen() {
    const el = app();
    return !!el && el.classList.contains(OPEN_CLASS);
  }

  function setOpen(open) {
    const el = app();
    if (!el) {
      return;
    }
    el.classList.toggle(OPEN_CLASS, open);
    // Plusieurs déclencheurs coexistent (barre supérieure, états vides des
    // panneaux) : tous doivent refléter l'état du tiroir.
    document.querySelectorAll("[data-edc-rail-toggle]").forEach(function (t) {
      t.setAttribute("aria-expanded", open ? "true" : "false");
    });
    // Le tiroir couvre la page : on gèle le défilement du document derrière lui.
    document.body.style.overflow = open ? "hidden" : "";
    if (open) {
      const rail = document.getElementById("edc-rail");
      const first = rail && rail.querySelector("[data-edc-rail-close]");
      if (first) {
        first.focus();
      }
    }
  }

  window.edc.register("rail", {
    open: function () {
      setOpen(true);
    },
    close: function () {
      setOpen(false);
    },
    init: function () {
      document.addEventListener("click", function (evt) {
        if (evt.target.closest("[data-edc-rail-toggle]")) {
          setOpen(!isOpen());
          return;
        }
        if (evt.target.closest("[data-edc-rail-close]")) {
          setOpen(false);
          return;
        }
        // Naviguer depuis le tiroir (session, ticket, projet, onglet) doit le
        // refermer : les liens rechargent la page, mais les actions htmx du rail
        // (nouvelle session, suppression) la laisseraient ouverte sur le contenu.
        if (isOpen() && evt.target.closest("#edc-rail a, #edc-rail button")) {
          setOpen(false);
        }
      });

      document.addEventListener("keydown", function (evt) {
        if (evt.key === "Escape" && isOpen()) {
          setOpen(false);
        }
      });

      // Repasser en desktop pendant que le tiroir est ouvert doit restaurer
      // l'état normal (rail en colonne, défilement du document rendu).
      const desktop = window.matchMedia(DESKTOP);
      const onChange = function (e) {
        if (e.matches) {
          setOpen(false);
        }
      };
      if (desktop.addEventListener) {
        desktop.addEventListener("change", onChange);
      } else if (desktop.addListener) {
        desktop.addListener(onChange);
      }
    },
  });
})();

// ── Module menu : petit menu déroulant (actions d'en-tête sur mobile) ────────
//
// Un conteneur `[data-edc-menu]` porte un déclencheur `[data-edc-menu-toggle]`
// et son panneau ; l'ouverture est signalée par la classe
// `<bloc>--open` posée sur le conteneur, le CSS décidant s'il y a menu ou non
// (sur grand écran les actions sont alignées et le déclencheur masqué).
// Le panneau est du markup ordinaire, remplacé au fil des swaps htmx : les
// gestionnaires sont donc posés en délégation sur `document`.
(function () {
  "use strict";

  function openClass(menu) {
    // La classe d'état dérive de la classe de bloc du conteneur
    // (`edc-chat-header__tools` → `edc-chat-header__tools--open`).
    return menu.classList[0] + "--open";
  }

  function setOpen(menu, open) {
    menu.classList.toggle(openClass(menu), open);
    const toggle = menu.querySelector("[data-edc-menu-toggle]");
    if (toggle) {
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
    }
  }

  function closeAll(except) {
    document.querySelectorAll("[data-edc-menu]").forEach(function (menu) {
      if (menu !== except) {
        setOpen(menu, false);
      }
    });
  }

  window.edc.register("menu", {
    init: function () {
      document.addEventListener("click", function (evt) {
        const toggle = evt.target.closest("[data-edc-menu-toggle]");
        const menu = toggle && toggle.closest("[data-edc-menu]");
        if (menu) {
          const open = !menu.classList.contains(openClass(menu));
          closeAll(menu);
          setOpen(menu, open);
          return;
        }
        // Clic ailleurs — y compris sur une action du menu, qui ouvre une
        // modale ou déclenche une requête htmx : le menu se referme.
        closeAll(null);
      });

      document.addEventListener("keydown", function (evt) {
        if (evt.key === "Escape") {
          closeAll(null);
        }
      });
    },
  });
})();

// ── Module reconnect : coupure & reconnexion du flux SSE ─────────────────────
//
// L'extension SSE d'htmx tente une reconnexion automatique en cas de coupure.
// On affiche pendant ce temps un bandeau discret ; à la reprise (htmx:sseOpen)
// il disparaît. Après plusieurs échecs consécutifs, on abandonne la
// reconnexion et on remplace le flux par un encart d'erreur actionnable
// « Réessayer » (même contrat que l'erreur serveur de la Phase 1.4).
(function () {
  "use strict";

  const MAX_RETRIES = 5;
  // Délai de confirmation d'une coupure : EventSource déclenche « error » à
  // chaque fermeture de connexion, y compris celle, normale, que le serveur
  // opère après l'événement « done » — htmx:sseError seul ne distingue donc pas
  // une coupure d'une fin de flux. On attend de voir si htmx:sseClose (posé par
  // sse-close="done") suit de près avant de crier à la coupure : sans cela, un
  // bandeau « Connexion interrompue » s'affiche sous chaque réponse terminée,
  // et reste à l'écran puisque plus aucune ouverture ne vient l'effacer.
  const CLOSE_GRACE_MS = 500;
  const failures = new WeakMap();
  const closed = new WeakSet();

  function container(evt) {
    const t = evt.target;
    return t && t.closest ? t.closest("[sse-connect]") : null;
  }

  function banner(c) {
    let b = c.querySelector(".edc-stream-reconnect");
    if (!b) {
      b = document.createElement("div");
      b.className = "edc-stream-reconnect";
      b.setAttribute("role", "status");
      b.textContent = "Connexion interrompue, reconnexion…";
      c.prepend(b);
    }
  }

  function clearBanner(c) {
    const b = c.querySelector(".edc-stream-reconnect");
    if (b) {
      b.remove();
    }
  }

  function giveUp(evt, c) {
    if (evt.detail && evt.detail.source) {
      evt.detail.source.close();
    }
    const url = c.getAttribute("sse-connect") || "";
    const retry = url.replace(/\/stream$/, "/retry");
    // Construction par API DOM (setAttribute n'interprète pas de HTML) plutôt
    // qu'innerHTML interpolé : l'URL de retry, bien que dérivée d'un attribut
    // posé par le serveur, ne transite jamais par une chaîne HTML.
    const card = document.createElement("div");
    card.className = "edc-stream-error";
    card.setAttribute("role", "alert");
    const body = document.createElement("div");
    body.className = "edc-stream-error__body";
    const msg = document.createElement("div");
    msg.className = "edc-stream-error__msg";
    msg.textContent =
      "La connexion au serveur a été perdue. Veuillez réessayer.";
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "edc-btn edc-btn--secondary edc-btn--sm";
    btn.textContent = "Réessayer";
    btn.setAttribute("hx-post", retry);
    btn.setAttribute("hx-target", "#messages");
    btn.setAttribute("hx-swap", "beforeend");
    body.appendChild(msg);
    body.appendChild(btn);
    card.appendChild(body);
    // Remplacer tout le conteneur SSE (et donc son sse-connect) évite qu'htmx
    // ne relance aussitôt une connexion en re-traitant l'élément.
    c.replaceWith(card);
    if (window.htmx) {
      window.htmx.process(card);
    }
    document.body.dispatchEvent(new CustomEvent("edc:stream-abort"));
  }

  window.edc.register("reconnect", {
    init: function () {
      document.body.addEventListener("htmx:sseError", function (evt) {
        const c = container(evt);
        if (!c) {
          return;
        }
        // Fin de flux déjà constatée : la « coupure » est la fermeture que le
        // serveur vient d'opérer, il n'y a rien à signaler.
        if (closed.has(c)) {
          return;
        }
        window.setTimeout(function () {
          if (closed.has(c) || !c.isConnected) {
            return;
          }
          const n = (failures.get(c) || 0) + 1;
          failures.set(c, n);
          if (n < MAX_RETRIES) {
            banner(c);
          } else {
            giveUp(evt, c);
          }
        }, CLOSE_GRACE_MS);
      });
      document.body.addEventListener("htmx:sseOpen", function (evt) {
        const c = container(evt);
        if (!c) {
          return;
        }
        failures.set(c, 0);
        clearBanner(c);
      });
      // Fermeture demandée par le serveur (sse-close="done") : le flux est allé
      // à son terme, succès comme erreur applicative.
      document.body.addEventListener("htmx:sseClose", function (evt) {
        const c = container(evt);
        if (!c) {
          return;
        }
        closed.add(c);
        clearBanner(c);
      });
    },
  });
})();

// ── Module editor : arrêt de génération & réédition d'un message ─────────────
//
// Deux gestes clavier, complémentaires des boutons :
//   - Échap pendant une génération arrête celle-ci (le bouton d'arrêt qui a
//     remplacé l'envoi est simplement déclenché — la requête reste pilotée par
//     htmx) ;
//   - Échap dans une zone d'édition abandonne la correction, comme le bouton
//     « Annuler ».
//
// S'y ajoute la mise au point automatique du champ d'édition à son insertion :
// le curseur est placé en fin de texte, pour corriger la fin d'une phrase sans
// avoir à re-cliquer.
(function () {
  "use strict";

  function focusEditors(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }
    root.querySelectorAll("[data-edc-autofocus]").forEach(function (el) {
      el.focus();
      if (typeof el.setSelectionRange === "function") {
        const end = el.value.length;
        el.setSelectionRange(end, end);
      }
    });
  }

  function onKeydown(evt) {
    if (evt.key !== "Escape") {
      return;
    }
    // Dans une zone d'édition : abandon de la correction, sans toucher au reste.
    const editor =
      evt.target.closest &&
      evt.target.closest(".edc-message-editor, [data-edc-title-editor]");
    if (editor) {
      const cancel = editor.querySelector("[hx-get]");
      if (cancel) {
        evt.preventDefault();
        cancel.click();
      }
      return;
    }
    // Sinon, et seulement si une génération est en cours : arrêt.
    const form = document.querySelector(".edc-chat__composer--busy");
    const stop = form && form.querySelector("[data-edc-stop]");
    if (stop) {
      evt.preventDefault();
      stop.click();
    }
  }

  window.edc.register("editor", {
    init: function () {
      document.addEventListener("keydown", onKeydown);
      // htmx:load vise l'élément inséré ; htmx:afterSwap viserait l'élément
      // remplacé, déjà détaché du document quand l'éditeur prend sa place.
      document.body.addEventListener("htmx:load", function (evt) {
        focusEditors(evt.detail.elt);
      });
      // Le titre rédigé par l'agent peut arriver pendant un renommage : il ne
      // doit pas emporter la saisie. Il est enregistré, et « Annuler » l'affiche.
      document.body.addEventListener("htmx:oobBeforeSwap", function (evt) {
        if (evt.detail.target.matches("[data-edc-title-editor]")) {
          evt.detail.shouldSwap = false;
        }
      });
    },
  });
})();

// ── Module search : recherche de conversation ────────────────────────────────
//
// Ctrl K (ou Cmd K) place le curseur dans le champ, en ouvrant d'abord le rail
// s'il est replié. Entrée ouvre le premier résultat, Échap vide le champ.
(function () {
  "use strict";

  // Recherche à laquelle répond la liste affichée, et attente de celle qui
  // correspondra au champ quand Entrée la devance.
  let listed = "";
  let openFirst = false;

  function clickFirst() {
    openFirst = false;
    const first = document.querySelector("#session-list .edc-session-item__link");
    if (first) {
      first.click();
    }
  }

  function onSettle(evt) {
    const field = document.querySelector("[data-edc-search]");
    const detail = evt.detail;
    if (!field || !detail.requestConfig || detail.requestConfig.elt !== field) {
      return;
    }
    listed = detail.requestConfig.parameters.q || "";
    if (openFirst && listed === field.value) {
      clickFirst();
    }
  }

  function onKeydown(evt) {
    const field = document.querySelector("[data-edc-search]");
    if (!field || evt.isComposing) {
      return;
    }
    if ((evt.ctrlKey || evt.metaKey) && !evt.altKey && !evt.shiftKey && evt.key.toLowerCase() === "k") {
      evt.preventDefault();
      const toggle = document.querySelector("[data-edc-rail-toggle]");
      if (toggle && toggle.offsetParent && toggle.getAttribute("aria-expanded") !== "true") {
        toggle.click();
      }
      field.focus();
      field.select();
      return;
    }
    if (evt.target !== field) {
      return;
    }
    openFirst = false;
    if (evt.key === "Escape") {
      // Échap arrête sinon la génération en cours (cf. module editor).
      evt.preventDefault();
      evt.stopPropagation();
      if (field.value) {
        field.value = "";
        field.dispatchEvent(new Event("input", { bubbles: true }));
      } else {
        field.blur();
      }
    } else if (evt.key === "Enter") {
      evt.preventDefault();
      if (field.value.trim() && listed === field.value) {
        clickFirst();
      } else {
        openFirst = field.value.trim() !== "";
      }
    }
  }

  window.edc.register("search", {
    init: function () {
      document.addEventListener("keydown", onKeydown, true);
      document.addEventListener("htmx:afterSettle", onSettle);
      // La liste se relit aussi d'elle-même (edc:activity, fin d'une réponse).
      // Pendant un changement de conversation, ce serait retirer de la page le
      // lien cliqué : htmx n'en changerait plus l'adresse. La nouvelle
      // conversation arrive de toute façon avec sa liste à jour.
      document.addEventListener("htmx:beforeSwap", function (evt) {
        const config = evt.detail.requestConfig;
        if (
          config &&
          config.elt.matches("[data-edc-search]") &&
          (config.parameters.q || "") === listed &&
          document.querySelector("#session-list .htmx-request")
        ) {
          evt.detail.shouldSwap = false;
        }
      });
      document.addEventListener("htmx:afterRequest", function (evt) {
        if (evt.target.matches("[data-edc-search]") && !evt.detail.successful) {
          openFirst = false;
        }
      });
      // Modifier la recherche annule l'attente, même à la souris (croix du
      // champ, collage), sans passer par le clavier.
      document.addEventListener("input", function (evt) {
        if (evt.target.matches("[data-edc-search]")) {
          openFirst = false;
        }
      });
    },
  });
})();

// ── Module navigation : changer de conversation sans recharger la page ───────
//
// Un lien de session du rail ne remplace que le contenu principal (hx-boost,
// cf. page.ChatContent). Pour que le changement paraisse immédiat, la session
// visée est marquée dans la liste dès le clic, et sa réponse demandée dès le
// survol : le navigateur la garde quelques secondes, le clic la trouve en cache.
(function () {
  "use strict";

  const HOVER_MS = 65; // écarte un simple passage de la souris sur la liste
  const PREFETCH_TTL_MS = 5000; // aligné sur le max-age du serveur
  const prefetched = new Map();
  const SCROLL_MS = 150;
  let hover = null;
  let lastScroll = 0;

  function link(evt) {
    return evt.target.closest ? evt.target.closest("a[data-edc-session]") : null;
  }

  function isActive(a) {
    return a.getAttribute("aria-current") === "page";
  }

  function prefetch(a) {
    const saveData = navigator.connection && navigator.connection.saveData;
    const last = prefetched.get(a.href);
    if (saveData || isActive(a) || (last && Date.now() - last < PREFETCH_TTL_MS)) {
      return;
    }
    prefetched.set(a.href, Date.now());
    // « reload » : ne jamais resservir une réponse antérieure à ce survol.
    fetch(a.href, {
      cache: "reload",
      headers: { "HX-Request": "true", "HX-Boosted": "true", "X-Edc-Prefetch": "1" },
    }).catch(function () {
      prefetched.delete(a.href);
    });
  }

  function markActive(path) {
    document.querySelectorAll("a[data-edc-session]").forEach(function (a) {
      const active = a.getAttribute("href") === path;
      a.closest(".edc-session-item").classList.toggle("edc-session-item--active", active);
      if (active) {
        a.setAttribute("aria-current", "page");
      } else {
        a.removeAttribute("aria-current");
      }
    });
  }

  function content(evt) {
    const target = evt.detail && evt.detail.target;
    return target && target.id === "edc-content" ? target : null;
  }

  // loadPage remplace un échange impossible par une vraie page : celle demandée,
  // ou la page en cours si l'adresse n'accepte pas d'être seulement visitée.
  function loadPage(evt) {
    if (evt.detail.requestConfig.verb === "get") {
      window.location.href = evt.detail.pathInfo.requestPath;
    } else {
      window.location.reload();
    }
  }

  window.edc.register("navigation", {
    init: function () {
      document.addEventListener("pointerover", function (evt) {
        const a = link(evt);
        window.clearTimeout(hover);
        if (a && evt.pointerType === "mouse" && Date.now() - lastScroll > SCROLL_MS) {
          hover = window.setTimeout(prefetch, HOVER_MS, a);
        }
      });
      // Faire défiler la liste fait passer ses liens sous une souris immobile :
      // ce n'est pas en survoler un.
      document.addEventListener(
        "scroll",
        function (evt) {
          if (evt.target !== document && evt.target.querySelector("a[data-edc-session]")) {
            lastScroll = Date.now();
            window.clearTimeout(hover);
          }
        },
        { capture: true, passive: true },
      );
      document.addEventListener("pointerdown", function (evt) {
        const a = link(evt);
        if (a && evt.button === 0) {
          prefetch(a);
        }
      });

      document.body.addEventListener("htmx:beforeRequest", function (evt) {
        const target = content(evt);
        if (target) {
          target.setAttribute("aria-busy", "true");
          if (evt.detail.requestConfig.verb === "get") {
            markActive(evt.detail.pathInfo.requestPath);
          }
        }
      });
      // Tout ce qui n'est pas le fragment attendu (session expirée, redirigée
      // vers la connexion ; conversation supprimée ailleurs ; panne) relève
      // d'une vraie page : on y va.
      document.body.addEventListener("htmx:beforeSwap", function (evt) {
        if (!content(evt) || evt.detail.xhr.getResponseHeader("X-Edc-Fragment")) {
          return;
        }
        evt.detail.shouldSwap = false;
        loadPage(evt);
      });
      document.body.addEventListener("htmx:sendError", function (evt) {
        if (content(evt)) {
          loadPage(evt);
        }
      });
      // Les résultats d'une recherche en cours restent affichés.
      document.body.addEventListener("htmx:oobBeforeSwap", function (evt) {
        const field = document.querySelector("[data-edc-search]");
        if (evt.detail.target.id === "session-list" && field && field.value.trim()) {
          evt.detail.shouldSwap = false;
        }
      });
      document.body.addEventListener("htmx:afterSwap", function (evt) {
        if (evt.target.id !== "edc-content") {
          return;
        }
        evt.target.removeAttribute("aria-busy");
        prefetched.clear();
        const input = document.querySelector(".edc-chat__composer-input");
        if (input && window.matchMedia("(pointer: fine)").matches) {
          input.focus({ preventScroll: true });
        }
      });
    },
  });
})();

// ── Module attach : fichiers joints au message en préparation ────────────────
//
// Un <input type="file"> n'affiche rien d'utile par lui-même et ne permet pas de
// retirer un fichier de sa sélection. Ce module tient donc la liste visible des
// fichiers choisis et reconstruit l'input via un DataTransfer — seule façon
// d'assigner une FileList — quand l'utilisateur en retire un.
//
// Les fichiers viennent du sélecteur, d'un glisser-déposer sur la conversation
// ou d'un collage dans la saisie (capture d'écran) ; ces deux derniers
// s'ajoutent à la sélection.
//
// Il gère aussi l'attribut « required » de la zone de saisie : un envoi réduit à
// des fichiers est légitime, mais un envoi entièrement vide ne l'est pas.
(function () {
  "use strict";

  function humanSize(bytes) {
    if (bytes < 1024) {
      return bytes + " o";
    }
    const units = ["Kio", "Mio", "Gio", "Tio"];
    let value = bytes / 1024;
    let i = 0;
    while (value >= 1024 && i < units.length - 1) {
      value /= 1024;
      i++;
    }
    return value.toFixed(1) + " " + units[i];
  }

  function input() {
    return document.querySelector("[data-edc-file-input]");
  }

  function list() {
    return document.querySelector("[data-edc-file-list]");
  }

  // remove reconstruit la sélection sans le fichier d'indice index. Une FileList
  // est immuable : elle ne peut être remplacée que par celle d'un DataTransfer.
  function remove(index) {
    const el = input();
    if (!el) {
      return;
    }
    const kept = new DataTransfer();
    Array.prototype.forEach.call(el.files, function (file, i) {
      if (i !== index) {
        kept.items.add(file);
      }
    });
    el.files = kept.files;
    render();
  }

  function render() {
    const el = input();
    const container = list();
    if (!el || !container) {
      return;
    }

    container.textContent = "";
    const files = el.files || [];
    container.hidden = files.length === 0;

    Array.prototype.forEach.call(files, function (file, i) {
      const item = document.createElement("span");
      item.className = "edc-composer-files__item";

      const name = document.createElement("span");
      name.className = "edc-composer-files__name";
      name.textContent = file.name;
      name.title = file.name;

      const size = document.createElement("span");
      size.className = "edc-composer-files__size";
      size.textContent = humanSize(file.size);

      const button = document.createElement("button");
      button.type = "button";
      button.className = "edc-composer-files__remove";
      button.setAttribute("aria-label", "Retirer ce fichier");
      button.textContent = "×";
      button.addEventListener("click", function () {
        remove(i);
      });

      item.appendChild(name);
      item.appendChild(size);
      item.appendChild(button);
      container.appendChild(item);
    });

    // Le texte cesse d'être obligatoire dès qu'un fichier accompagne l'envoi.
    const textarea = document.querySelector(".edc-chat__composer-input");
    if (textarea) {
      if (files.length > 0) {
        textarea.removeAttribute("required");
      } else {
        textarea.setAttribute("required", "");
      }
      // Portée par la saisie, seul champ visible, l'erreur empêche l'envoi et le
      // navigateur l'y affiche.
      let bytes = 0;
      Array.prototype.forEach.call(files, function (file) {
        bytes += file.size;
      });
      const limits = el.dataset;
      textarea.setCustomValidity(
        files.length > Number(limits.edcMaxFiles)
          ? limits.edcTooMany
          : bytes > Number(limits.edcMaxBytes)
            ? limits.edcTooLarge
            : "",
      );
    }
  }

  function add(files) {
    const el = input();
    const all = new DataTransfer();
    [el.files, files].forEach(function (source) {
      Array.prototype.forEach.call(source, function (file) {
        all.items.add(file);
      });
    });
    el.files = all.files;
    render();
    const textarea = document.querySelector(".edc-chat__composer-input");
    if (textarea) {
      textarea.focus();
    }
  }

  // dropZone retourne la conversation survolée par un glisser de fichiers, si
  // elle en accepte : un texte ou un lien déplacé n'est pas concerné.
  function dropZone(evt) {
    const hasFiles =
      evt.dataTransfer &&
      Array.prototype.indexOf.call(evt.dataTransfer.types, "Files") !== -1;
    return hasFiles && input() && evt.target.closest
      ? evt.target.closest("[data-edc-drop]")
      : null;
  }

  // droppedFiles écarte les dossiers : le navigateur les présente comme des
  // fichiers, mais échoue à les envoyer.
  function droppedFiles(transfer) {
    return Array.prototype.filter
      .call(transfer.items, function (item) {
        const entry = item.webkitGetAsEntry && item.webkitGetAsEntry();
        return item.kind === "file" && !(entry && entry.isDirectory);
      })
      .map(function (item) {
        return item.getAsFile();
      });
  }

  function highlight(zone) {
    document.querySelectorAll(".edc-chat--drop").forEach(function (el) {
      if (el !== zone) {
        el.classList.remove("edc-chat--drop");
      }
    });
    if (zone) {
      zone.classList.add("edc-chat--drop");
    }
  }

  function listenDrops() {
    document.addEventListener("dragover", function (evt) {
      const zone = dropZone(evt);
      highlight(zone);
      if (zone) {
        evt.preventDefault(); // sans quoi le navigateur ouvrirait le fichier
      }
    });
    document.addEventListener("dragleave", function (evt) {
      // relatedTarget nul : le pointeur a quitté la fenêtre.
      if (!evt.relatedTarget) {
        highlight(null);
      }
    });
    document.addEventListener("drop", function (evt) {
      const zone = dropZone(evt);
      highlight(null);
      if (zone) {
        evt.preventDefault();
        add(droppedFiles(evt.dataTransfer));
      }
    });
    document.addEventListener("paste", function (evt) {
      const files = evt.clipboardData && evt.clipboardData.files;
      // Un tableur ou un traitement de texte joint une image au texte copié :
      // c'est le texte qu'on veut coller.
      if (
        files &&
        files.length > 0 &&
        !evt.clipboardData.getData("text/plain") &&
        input() &&
        evt.target.matches &&
        evt.target.matches(".edc-chat__composer-input")
      ) {
        evt.preventDefault();
        add(files);
      }
    });
  }

  window.edc.register("attach", {
    init: function () {
      listenDrops();
      document.addEventListener("change", function (evt) {
        if (evt.target.matches && evt.target.matches("[data-edc-file-input]")) {
          render();
        }
      });
      // L'envoi réinitialise le formulaire (cf. page.Chat) : la liste affichée
      // doit suivre, sans quoi les fichiers déjà partis y resteraient.
      document.body.addEventListener("htmx:afterRequest", function (evt) {
        if (evt.target.matches && evt.target.matches(".edc-chat__composer")) {
          render();
        }
      });
    },
  });
})();
