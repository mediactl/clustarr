/*
 * The Settings forms' behaviour (settings CRUD design, 2026-09-24):
 *
 * - [data-add-row] inside a [data-rows] or [data-map] clones the
 *   <template data-row-template>, numbering the clone's inputs with the
 *   next free index in place of "__i__", and appends it to
 *   [data-rows-list]; [data-remove-row] removes its [data-row]. Rows the
 *   object already has render on the server, so a form works without this.
 *   Each Remove names its row ("Remove row 2 of Category folders"),
 *   renumbered after every Add and Remove (R6-settings-6). A list of
 *   objects' item is a group whose header reads its position and its
 *   title field's value ("2 · WEB 1080p", "New tier" while empty), kept
 *   live as rows come and go and as the field is typed, its Remove
 *   trailing that header; its Add may stand in the section's header,
 *   naming its list (R6-owner-tiers; remove ruling, 2026-12-14).
 * - [data-show-when="path=v1|v2"] hides an element until the input named
 *   path has one of the values ("" for unset); "path!=v1|v2" until it has
 *   none of them; clauses joined by "&" must all hold. [data-option-when]
 *   is the same for one option of a select or of a checkbox group. The
 *   inputs they watch are re-read on every change (2026-11-16: per field
 *   and per option, where only whole sections had conditions).
 * - The sections are collapsibles: a closed one holding an input a
 *   submit is refused for is opened first, and the Settings page remembers
 *   which of its sections were left open.
 * - [data-dynamic] is a section the server fills again when the field it
 *   names changes (htmx); input[data-fill] in it fills another input.
 * - A form is novalidate and checked here at submit: every refused field
 *   is marked one way, a message under it (style guide §5.3).
 * - [data-picker-field] is a long choice's pop-up row: its Picker sheet
 *   lands in #settings-picker, and a tap there fills the row's input.
 *
 * Bound once by delegation; re-run on htmx swaps.
 */
(function () {
  function nextIndex(list) {
    var n = 0;
    list.querySelectorAll(':scope > [data-row]').forEach(function (row) {
      row.querySelectorAll('[name]').forEach(function (input) {
        var m = /(?:^|\.)(\d+)(?:\.|$)/.exec(input.getAttribute('name') || '');
        if (m) n = Math.max(n, parseInt(m[1], 10) + 1);
      });
    });
    return Math.max(n, list.querySelectorAll(':scope > [data-row]').length);
  }

  // A row-list's new row (R3-settings-13): its first field takes the focus
  // and the row comes into view inside the sheet's body, the nearest edge
  // (smooth, at once under reduced motion), so the person types at once.
  function focusRow(row) {
    if (!row || !row.isConnected) return;
    // An item's title field first (its Name), so its header follows the typing.
    var first = titleInput(row) || row.querySelector('input:not([type="hidden"]):not([disabled]), textarea:not([disabled]), [data-slot="select-trigger"]:not([disabled]), [data-slot="switch"]');
    var smooth = window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth';
    // The row comes into view first, then its key takes the focus without
    // scrolling the sheet again, so both fields are above the foot (R5-settings-5).
    row.scrollIntoView({ block: 'nearest', behavior: smooth });
    if (first) first.focus({ preventScroll: true });
  }

  document.addEventListener('click', function (e) {
    var add = e.target.closest ? e.target.closest('[data-add-row]') : null;
    if (add) {
      var box = add.closest('[data-rows], [data-map]');
      if (!box) { // Add in the section's header names its list
        var name = add.getAttribute('data-add-row');
        var scope = add.closest('[data-slot="card"]') || add.closest('form');
        if (scope && name) {
          box = Array.prototype.find.call(scope.querySelectorAll('[data-rows]'), function (b) { return b.getAttribute('data-rows') === name; }) || null;
        }
        openSectionOf(add);
      }
      var tpl = box && box.querySelector('template[data-row-template]');
      var list = box && box.querySelector('[data-rows-list]');
      if (!tpl || !list) return;
      var i = String(nextIndex(list));
      var frag = tpl.content.cloneNode(true);
      var added = frag.firstElementChild;
      // aria-controls too: a select component finds its popup by it, so a
      // clone that kept the template's would open the template's list.
      frag.querySelectorAll('[name], [id], [for], [aria-controls]').forEach(function (el) {
        ['name', 'id', 'for', 'aria-controls'].forEach(function (attr) {
          var v = el.getAttribute(attr);
          if (v && v.indexOf('__i__') >= 0) el.setAttribute(attr, v.split('__i__').join(i));
        });
      });
      list.appendChild(frag);
      nameRemoves(list);
      applyConditions();
      focusRow(added);
      return;
    }
    var remove = e.target.closest ? e.target.closest('[data-remove-row]') : null;
    if (remove) {
      var row = remove.closest('[data-row]');
      var from = row && row.parentElement;
      // An item's Remove trails its header (2026-12-14, remove ruling): the
      // focus goes to the item that takes its place -- the next one's title,
      // else the one before, else the list's Add -- never to the page, and
      // never to another Remove a second Enter would press.
      var after = null;
      if (row && row.matches('[data-row-group]') && remove === document.activeElement) {
        var next = row.nextElementSibling || row.previousElementSibling;
        after = next && next.querySelector(':scope > [data-row-head] > [data-row-title]');
        if (!after) {
          var box = row.closest('[data-rows]');
          var name = box && box.getAttribute('data-rows');
          var scope = box && (box.closest('[data-slot="card"]') || box.closest('form'));
          after = scope && name ? scope.querySelector('[data-add-row="' + name + '"]') : null;
        }
      }
      if (row) row.remove();
      if (from) nameRemoves(from);
      if (after) {
        if (after.matches('[data-row-title]')) after.setAttribute('tabindex', '-1');
        after.focus({ preventScroll: true });
      }
    }
  });

  // A row's Remove names its row, out of context as VoiceOver lists it
  // (HIG Accessibility): "Remove row {n} of {field label}", n counted from
  // 1 in its [data-rows-list]; the visible word stays "Remove". An item
  // of a list of objects is "Remove tier {n}, {its name}" and its header's
  // number is renewed with it (R6-owner-tiers). A row list
  // (and a map's pairs, a quality profile's tiers) is renumbered whenever
  // a row comes or goes.
  function nameRemoves(list) {
    var box = list.closest('[data-rows], [data-map]');
    var title = box && box.querySelector('[data-rows-head] [data-slot="field-label"]');
    var label = title ? title.textContent.replace(/\s+/g, ' ').trim() : '';
    var noun = box ? box.getAttribute('data-row-noun') : '';
    var n = 0;
    Array.prototype.forEach.call(list.children, function (row) {
      if (!row.matches('[data-row]')) return;
      n++;
      var head = row.querySelector(':scope > [data-row-head]');
      var number = head && head.querySelector('[data-row-number]');
      if (number) number.textContent = String(n);
      row.querySelectorAll('[data-remove-row]').forEach(function (button) {
        if (button.closest('[data-row]') !== row) return; // a nested list's own
        if (noun) {
          var named = head ? head.querySelector('[data-row-name]') : null;
          var what = named && !named.hasAttribute('data-empty') ? ', ' + named.textContent.trim() : '';
          button.setAttribute('aria-label', 'Remove ' + noun + ' ' + n + what);
        } else {
          button.setAttribute('aria-label', 'Remove row ' + n + (label ? ' of ' + label : ''));
        }
      });
    });
  }

  // An item's title field: the input of its own fields whose name ends in
  // the item's data-row-title-field ("tiers.2.name").
  function titleInput(row) {
    var leaf = row && row.getAttribute('data-row-title-field');
    if (!leaf) return null;
    var found = null;
    row.querySelectorAll('input[name], textarea[name]').forEach(function (el) {
      if (found || el.type === 'hidden' || el.closest('[data-row]') !== row) return;
      var name = el.getAttribute('name');
      if (name.slice(-(leaf.length + 1)) === '.' + leaf) found = el;
    });
    return found;
  }
  // The item's header follows its title field as it is typed.
  document.addEventListener('input', function (e) {
    var el = e.target;
    var row = el && el.closest ? el.closest('[data-row-group]') : null;
    if (!row || titleInput(row) !== el) return;
    var named = row.querySelector(':scope > [data-row-head] [data-row-name]');
    if (!named) return;
    var value = el.value.trim();
    var box = row.closest('[data-rows]');
    var noun = box ? box.getAttribute('data-row-noun') : '';
    if (value) {
      named.textContent = value;
      named.removeAttribute('data-empty');
    } else {
      named.textContent = 'New ' + (noun || 'item');
      named.setAttribute('data-empty', '');
    }
    if (row.parentElement) nameRemoves(row.parentElement);
  });
  // every settings form's lists: a form lands in the modal region by a
  // swap whose loaded element need not hold it yet (the dialog is portalled)
  function nameAllRemoves() {
    document.querySelectorAll('form[data-settings-form]').forEach(function (form) {
      form.querySelectorAll('[data-rows-list]').forEach(nameRemoves);
    });
  }

  // The current values of the field named name: a select's value, every
  // checked box of a checkbox group, each line of a list, a text input's
  // value; a lone checkbox reads true or its hidden false. A field a
  // condition hides reads as unset, so what depends on it follows.
  function valuesOf(form, name) {
    var inputs = form.querySelectorAll('[name="' + name.replace(/"/g, '\\"') + '"]');
    var out = [], hiddenFalse = false;
    inputs.forEach(function (el) {
      if (el.closest('[data-cond-hidden]')) return;
      if (el.type === 'checkbox') {
        if (el.checked) out.push(el.value);
      } else if (el.tagName === 'TEXTAREA') {
        el.value.split('\n').forEach(function (line) {
          line = line.trim();
          if (line) out.push(line);
        });
      } else if (el.type === 'hidden' && el.value === 'false') {
        hiddenFalse = true; // the hidden false under a checkbox
      } else if (!el.disabled || el.type === 'hidden') {
        out.push(el.value);
      }
    });
    if (!out.length) out.push(hiddenFalse ? 'false' : '');
    return out;
  }

  // holds evaluates a rule: clauses joined by "&", each "path=v1|v2" (the
  // field has one of the values) or "path!=v1|v2" (it has none of them).
  function holds(form, rule) {
    return rule.split('&').every(function (clause) {
      var m = /^(.*?)(!=|=)(.*)$/.exec(clause);
      if (!m) return true;
      var values = m[3].split('|');
      var hit = valuesOf(form, m[1]).some(function (v) { return values.indexOf(v) >= 0; });
      return m[2] === '=' ? hit : !hit;
    });
  }

  // An opened select's popup is portaled out of its form (to <body>, or
  // into a dialog's portal), so an option finds its form through its
  // trigger.
  function formOf(el) {
    var form = el.closest('form');
    if (!form && el.matches && el.matches('[data-slot="select-item"]')) {
      var trigger = triggerOfOption(el);
      form = trigger && trigger.closest('form');
    }
    return form || document.querySelector('form[data-settings-form]') || document;
  }

  // The select component's trigger for one of its options: the trigger
  // names its popup by id (data-templ-controls), as select.js links them.
  function triggerOfOption(option) {
    var popup = option.closest('[data-slot="select-content"]');
    if (!popup || !popup.id) return null;
    return document.querySelector('[data-slot="select-trigger"][data-templ-controls="' + popup.id + '"]');
  }

  // applyConditions shows what its condition holds for and hides the rest:
  // sections and fields ([data-show-when]) and single options of a choice
  // ([data-option-when]). A hidden field reads as unset, so the pass repeats
  // until nothing moves. A choice left on an option that is no longer
  // offered is cleared, except as the page loads: what an object already
  // holds is shown as it is.
  function applyConditions(initial) {
    initial = initial === true; // an event, or nothing, is a change
    for (var pass = 0, moved = true; moved && pass < 6; pass++) {
      moved = false;
      document.querySelectorAll('[data-show-when], [data-option-when]').forEach(function (el) {
        var rule = el.getAttribute('data-show-when') || el.getAttribute('data-option-when') || '';
        var show = holds(formOf(el), rule);
        if (el.hasAttribute('data-cond-hidden') === !show && el.hidden === !show) return;
        moved = true;
        el.hidden = !show;
        el.toggleAttribute('data-cond-hidden', !show);
      });
    }
    // an option of a select: out of reach while hidden
    document.querySelectorAll('[data-slot="select-item"][data-option-when]').forEach(function (item) {
      var off = item.hasAttribute('data-cond-hidden');
      item.toggleAttribute('data-disabled', off);
      if (off) item.setAttribute('aria-disabled', 'true'); else item.removeAttribute('aria-disabled');
      if (off && !initial && item.hasAttribute('data-selected')) {
        var trigger = triggerOfOption(item);
        if (trigger && trigger.getAttribute('aria-readonly') !== 'true' && window.templ && window.templ.select) {
          window.templ.select.setValue(trigger, '');
        }
      }
    });
    // an option of a checkbox group posts nothing while hidden; and a
    // hidden section must not block submission on its required inputs
    document.querySelectorAll('[data-cond-off]').forEach(function (input) {
      if (input.closest('[data-cond-hidden]')) return;
      input.disabled = false;
      input.removeAttribute('data-cond-off');
    });
    document.querySelectorAll('[data-cond-hidden]').forEach(function (el) {
      var sel = el.hasAttribute('data-option-when') ? 'input[type="checkbox"]' : '[required]';
      el.querySelectorAll(sel).forEach(function (input) {
        if (input.disabled || input.type === 'hidden') return;
        input.disabled = true;
        input.setAttribute('data-cond-off', '');
      });
    });
  }

  document.addEventListener('change', function (e) {
    if (e.target && e.target.name) applyConditions();
    // a change answers a refusal: the control's mark and message go
    // (a select component posts through its visually hidden input, which
    // markOf maps to its trigger)
    unmark(e.target);
  });
  document.addEventListener('input', function (e) { unmark(e.target); });

  // The select component renders its hidden input after its children, so
  // after the trigger among its siblings (select.js' inputFor and
  // triggerOfInput walk the same way).
  var SELECT_INPUT = 'input[aria-hidden="true"][tabindex="-1"]';
  function selectTriggerOf(input) {
    if (!input.matches || !input.matches(SELECT_INPUT)) return null;
    var el = input.previousElementSibling;
    while (el && !(el.matches && el.matches('[data-slot="select-trigger"]'))) el = el.previousElementSibling;
    return el;
  }

  // ----- One invalid style (style guide §5.3; R1-settings-6, 2026-12-08) --
  // Every settings form is novalidate: at submit (capture, before htmx)
  // each control is checked here, and every refused one is marked the same
  // way, in place of the browser's bubble over the first: aria-invalid on
  // what the person sees (a select's trigger, a pop-up row, a switch, else
  // the control), its red ring the theme's, and a Footnote message under
  // the field, named by the control's aria-describedby. The first is
  // brought to the middle of the sheet's body and focused; typing or a
  // choice takes its own mark away.
  var PICKER_INPUT = 'input[data-picker-input]';
  function markOf(el) {
    if (!el || !el.matches) return null;
    if (el.matches(PICKER_INPUT)) {
      var row = el.previousElementSibling;
      return row && row.matches('[data-picker-field]') ? row : null;
    }
    var trigger = selectTriggerOf(el);
    if (trigger) return trigger;
    var sw = el.type === 'checkbox' ? el.previousElementSibling : null;
    if (sw && sw.matches('[data-slot="switch"]')) return sw;
    return el;
  }
  // refusal is what the control is refused for, "" when it is not: its
  // own data-invalid-message, else the app's sentence for the refusal, in
  // one voice whatever the browser's locale (R6-settings-5); never the
  // browser's validationMessage.
  function refusal(el) {
    if (el.disabled || el.closest('[data-cond-hidden]')) return '';
    var mark = markOf(el);
    var own = el.getAttribute('data-invalid-message') || (mark && mark.getAttribute('data-invalid-message'));
    if (el.matches(PICKER_INPUT)) {
      // a hidden input is never validated by the browser
      return mark && mark.getAttribute('aria-required') === 'true' && el.value === '' ? own || 'Choose one.' : '';
    }
    if (!el.willValidate || el.validity.valid) return '';
    return own || sentenceFor(el);
  }
  // sentenceFor words a refusal the control states no message for.
  function sentenceFor(el) {
    var v = el.validity;
    var min = el.getAttribute('min') || '', max = el.getAttribute('max') || '';
    if (v.valueMissing) return isChoice(el) ? 'Choose one.' : 'Enter a value.';
    if (v.badInput && el.type === 'number') return 'Use a number.';
    if (v.rangeUnderflow || v.rangeOverflow) {
      if (min !== '' && max !== '') return 'Use a number from ' + min + ' to ' + max + '.';
      return v.rangeUnderflow ? 'Use a number of at least ' + min + '.' : 'Use a number no more than ' + max + '.';
    }
    if (v.stepMismatch) return el.getAttribute('step') === '1' ? 'Use a whole number.' : 'Use a number.';
    if (v.typeMismatch && el.type === 'url') return 'Use a full address, like https://example.com.';
    return 'Check the format.';
  }
  // isChoice: the control is a choice (a select, or a select component's
  // hidden input, whose mark is its trigger).
  function isChoice(el) {
    var mark = markOf(el);
    return el.tagName === 'SELECT' || (mark && mark !== el && mark.matches('[data-slot="select-trigger"]'));
  }
  var invalidSeq = 0;
  function markInvalid(mark, text) {
    var id = mark.getAttribute('data-invalid-id');
    if (!id) {
      id = (mark.id || 'settings-field-' + (++invalidSeq)) + '-invalid';
      mark.setAttribute('data-invalid-id', id);
    }
    mark.setAttribute('aria-invalid', 'true');
    var msg = document.getElementById(id);
    if (!msg) {
      msg = document.createElement('p');
      msg.id = id;
      msg.setAttribute('data-invalid-message', '');
      msg.className = 'text-footnote';
      msg.style.color = 'var(--red-text)';
      var host = mark.closest('[data-slot="field"]');
      if (host) host.appendChild(msg); else mark.insertAdjacentElement('afterend', msg);
    }
    msg.textContent = text;
    var by = (mark.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
    if (by.indexOf(id) < 0) by.push(id);
    mark.setAttribute('aria-describedby', by.join(' '));
  }
  function clearInvalid(mark) {
    var id = mark.getAttribute('data-invalid-id');
    mark.removeAttribute('aria-invalid');
    mark.removeAttribute('data-invalid-id');
    if (!id) return;
    var msg = document.getElementById(id);
    if (msg) msg.remove();
    var by = (mark.getAttribute('aria-describedby') || '').split(/\s+/).filter(function (x) { return x && x !== id; });
    if (by.length) mark.setAttribute('aria-describedby', by.join(' ')); else mark.removeAttribute('aria-describedby');
  }
  function unmark(el) {
    var mark = markOf(el);
    if (mark && mark.hasAttribute('data-invalid-id')) clearInvalid(mark);
  }
  // reveal opens the section holding el, brings it to the middle of the
  // sheet's body (at once under reduced motion) and focuses it. A section
  // that was closed lays its content out only after its trigger has run, so
  // the scroll waits, frame by frame (at most 20), until el has a box: one
  // measured before that put the field out of view (R6-settings-1).
  var REVEAL_FRAMES = 20;
  function reveal(el) {
    openSectionOf(el);
    var frames = 0;
    requestAnimationFrame(function place() {
      if (el.getBoundingClientRect().height <= 0 && ++frames < REVEAL_FRAMES) {
        requestAnimationFrame(place);
        return;
      }
      var smooth = !window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'smooth' : 'auto';
      var body = el.closest('[data-modal-body]');
      if (body) {
        var r = el.getBoundingClientRect(), b = body.getBoundingClientRect();
        var top = Math.max(0, body.scrollTop + (r.top - b.top) - (b.height - r.height) / 2);
        // A field many screens away (a long form's last section) is reached
        // at once to within one body height, and the rest glides, so it is
        // in view within the glide's time whatever the distance.
        var far = top - body.scrollTop;
        if (smooth === 'smooth' && Math.abs(far) > b.height) body.scrollTop = top - Math.sign(far) * b.height;
        body.scrollTo({ top: top, behavior: smooth });
      } else {
        el.scrollIntoView({ block: 'center', behavior: smooth });
      }
      el.focus({ preventScroll: true });
    });
  }
  // validate marks every refused control of form and reveals the first;
  // true when nothing is refused.
  function validate(form) {
    form.querySelectorAll('[data-invalid-id]').forEach(clearInvalid);
    var first = null;
    Array.prototype.forEach.call(form.elements, function (el) {
      var text = refusal(el);
      var mark = text && markOf(el);
      if (!mark) return;
      markInvalid(mark, text);
      if (!first) first = mark;
    });
    if (first) reveal(first);
    return !first;
  }
  // The markup says novalidate; a settings form drawn by another view
  // without it is made so before its first submit can raise the bubble.
  function noValidate(root) {
    if (!root || !root.querySelectorAll) return;
    if (root.matches && root.matches('form[data-settings-form]')) root.noValidate = true;
    root.querySelectorAll('form[data-settings-form]').forEach(function (f) { f.noValidate = true; });
  }
  document.addEventListener('htmx:load', function (e) {
    noValidate(e.target);
    nameAllRemoves();
  });

  // The form's sections and the Settings page's are collapsibles. A
  // closed one hides its inputs, and a browser cannot point at a required
  // input it cannot focus: the submit would simply do nothing. So before a
  // submit is checked, every closed section holding an input the browser
  // will refuse is opened.
  var TRIGGER = '[data-slot="collapsible-trigger"]';
  function isOpen(root) {
    var trigger = root && root.querySelector(TRIGGER);
    return !!trigger && trigger.getAttribute('aria-expanded') === 'true';
  }
  function openItem(root) {
    var trigger = root && root.querySelector(TRIGGER);
    if (trigger && trigger.getAttribute('aria-expanded') !== 'true') trigger.click();
  }
  function openSectionOf(el) {
    openItem(el.closest('[data-slot="collapsible"]'));
  }

  // The Settings page remembers which of its sections the reader left open
  // (theirs alone, in localStorage), and opens the one the address names.
  var OPEN_KEY = 'clustarr.settings.open';
  function settingsRoot() {
    return document.querySelector('[data-settings-sections]');
  }
  function rememberedSections() {
    try {
      var v = JSON.parse(localStorage.getItem(OPEN_KEY) || '[]');
      return Array.isArray(v) ? v : [];
    } catch (err) {
      return [];
    }
  }
  function openNamedSection() {
    var root = settingsRoot();
    var named = (location.hash || '').slice(1);
    var target = root && named && document.getElementById(named);
    if (!target || !target.hasAttribute('data-settings-kind')) return;
    openItem(target);
    target.scrollIntoView({ block: 'start' });
  }
  function restoreSections() {
    var root = settingsRoot();
    if (!root) return;
    var open = rememberedSections();
    root.querySelectorAll('[data-settings-kind]').forEach(function (section) {
      if (open.indexOf(section.getAttribute('data-settings-kind')) >= 0) openItem(section);
    });
    openNamedSection();
  }
  // A dialog's address is the page's hash too (#modal=...): opening or
  // closing one must not scroll to a section.
  window.addEventListener('hashchange', function (e) {
    if ((e.oldURL || '').indexOf('#modal=') >= 0 || (e.newURL || '').indexOf('#modal=') >= 0) return;
    openNamedSection();
  });
  document.addEventListener('click', function (e) {
    var root = settingsRoot();
    if (!root || !e.target.closest || !e.target.closest(TRIGGER)) return;
    if (!(window.templ && window.templ.collapsible)) return; // nothing can have moved yet
    // after the collapsible's own handler has moved the state
    setTimeout(function () {
      var open = [];
      root.querySelectorAll('[data-settings-kind]').forEach(function (section) {
        if (isOpen(section)) open.push(section.getAttribute('data-settings-kind'));
      });
      try { localStorage.setItem(OPEN_KEY, JSON.stringify(open)); } catch (err) { /* private mode */ }
    }, 0);
  });

  // A section the server fills again ([data-dynamic], the Indexer's
  // Definition) may carry values to fill elsewhere in the form
  // (input[data-fill=<name>]): the definition's address into Base URL, when
  // that is empty or still holds what an earlier fill put there.
  function applyFills(initial) {
    document.querySelectorAll('input[data-fill]').forEach(function (fill) {
      var form = formOf(fill);
      var target = form.querySelector('[name="' + fill.getAttribute('data-fill') + '"]');
      if (!target || target.readOnly) return;
      if (initial) {
        if (target.value === fill.value) target.setAttribute('data-filled', fill.value);
        return;
      }
      if (target.value === '' || target.value === target.getAttribute('data-filled')) {
        target.value = fill.value;
        target.setAttribute('data-filled', fill.value);
      }
    });
  }
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.target && e.target.hasAttribute && e.target.hasAttribute('data-dynamic')) applyFills(false);
  });
  document.addEventListener('input', function (e) {
    if (e.target && e.target.name && e.target.tagName === 'SELECT') applyConditions();
  });

  // Capture, ahead of htmx's own listener on the form: a refused submit
  // never reaches it.
  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.matches || !form.matches('form[data-settings-form]') || validate(form)) return;
    e.preventDefault();
    e.stopPropagation();
  }, true);

  // ----- A long choice's Picker sheet (style guide §4.5.4; R1-settings-2) --
  // The pop-up row asks for its sheet with the value the form holds, which
  // the sheet checks.
  document.addEventListener('htmx:configRequest', function (e) {
    var row = e.detail && e.detail.elt;
    if (!row || !row.matches || !row.matches('[data-picker-field]')) return;
    var input = row.nextElementSibling;
    if (input && input.matches(PICKER_INPUT)) e.detail.parameters.current = input.value;
  });
  // The search hides the rows it misses (by a lower-cased data-choice-text read once per row); a row its
  // condition hides stays hidden.
  // A search that leaves no row shows the sheet's empty state in the rows'
  // place, "No Results for “q”" (R3-settings-3); the sheet's frame is
  // fixed (modal.css, [data-sheet-search]), so nothing moves as it filters.
  document.addEventListener('input', function (e) {
    var q = e.target && e.target.closest ? e.target.closest('[data-choices-filter]') : null;
    var list = q && document.getElementById(q.getAttribute('data-choices-filter'));
    if (!list) return;
    var raw = q.value.trim(), needle = raw.toLowerCase(), shown = 0;
    list.querySelectorAll('[data-choice]').forEach(function (row) {
      var hide = row.hasAttribute('data-cond-hidden') || (needle !== '' && (row.getAttribute('data-choice-text') || '').indexOf(needle) < 0);
      if (row.hidden !== hide) row.hidden = hide;
      if (!hide) shown++;
    });
    var none = shown === 0;
    if (list.hidden !== none) list.hidden = none;
    var empty = list.parentElement && list.parentElement.querySelector('[data-picker-empty]');
    if (!empty) return;
    var title = empty.querySelector('[data-picker-empty-title]');
    if (title) title.textContent = raw ? 'No Results for \u201c' + raw + '\u201d' : 'No Results';
    if (empty.hidden !== !none) empty.hidden = !none;
  });
  // A field that opens holding a value to be replaced ([data-select-on-focus], the
  // Live TV guide picker's) selects it whole as it takes the focus on a pointer
  // screen, so typing replaces it; a touch screen's caret stays where it is tapped.
  document.addEventListener('focusin', function (e) {
    var f = e.target;
    if (!f || !f.matches || !f.matches('[data-select-on-focus]')) return;
    if (!window.matchMedia('(pointer: fine)').matches) return;
    f.select();
  });
  // A tap chooses: the field's input takes the value, the row its name, and
  // a change bubbles from the input, which [data-dynamic] (the Definition
  // section, hx-target this) refetches itself on. The sheet closes, and
  // modal.js gives the focus back to the pop-up row.
  function pickerRow(name) {
    var row = null;
    document.querySelectorAll('[data-picker-field]').forEach(function (r) {
      if (!row && r.getAttribute('data-picker-field') === name) row = r;
    });
    return row;
  }
  document.addEventListener('click', function (e) {
    var choice = e.target.closest ? e.target.closest('[data-settings-picker] [data-choice]') : null;
    if (!choice) return;
    var sheet = choice.closest('[data-settings-picker]');
    // A second activation while the first close runs (a double-click, a
    // second Enter) is ignored.
    if (sheet.hasAttribute('data-picker-closing')) return;
    var name = sheet.getAttribute('data-settings-picker');
    var row = pickerRow(name);
    var input = row && row.nextElementSibling;
    if (input && input.matches(PICKER_INPUT)) {
      var value = choice.getAttribute('data-choice') || '';
      if (input.value !== value) {
        input.value = value;
        var shown = row.querySelector('[data-picker-value]');
        var label = choice.querySelector('[data-choice-name]');
        if (shown) {
          // One unset presentation (R3-settings-14): only an optional
          // field offers the unset row, and it reads None.
          shown.textContent = value === '' ? 'None' : (label ? label.textContent : value);
          shown.toggleAttribute('data-empty', false);
        }
        input.dispatchEvent(new Event('change', { bubbles: true }));
      }
    }
    pickerClosing(sheet, e.detail === 0);
    if (window.templ && window.templ.dialog) window.templ.dialog.close('settings-picker-sheet');
  });

  // ----- The picker's close is one path (R3-carried-overlay-B2-regression-1, -2) --
  // A row (tap, double-click, Enter), Escape, Back, the scrim and Cancel all
  // end here: the sheet is marked closing (a second activation is ignored,
  // and a press on it moves no focus), and once its exit animation is done
  // (dialog-close; at once under reduced motion, whose fade is the only
  // wait) #settings-picker is emptied -- its hundreds of rows go -- and the
  // focus goes to the pop-up row that opened it. The vendored focus manager
  // gives the focus to the form sheet itself on a stacked close, and an
  // Escape or Back close never reached the old 50 ms emptying in some runs:
  // a fallback ends it even when no dialog-close comes.
  var PICKER_EXIT_MS = 450;
  function pickerClosing(sheet, byKey) {
    if (!sheet || sheet.hasAttribute('data-picker-closing')) return;
    sheet.setAttribute('data-picker-closing', '');
    sheet._pickerKey = !!byKey;
    sheet._pickerTimer = setTimeout(function () { pickerDone(sheet); }, PICKER_EXIT_MS);
  }
  function pickerDone(sheet) {
    if (!sheet || sheet._pickerDone) return;
    sheet._pickerDone = true;
    clearTimeout(sheet._pickerTimer);
    var name = sheet.getAttribute('data-settings-picker');
    var box = document.getElementById('settings-picker');
    if (box && !document.querySelector('[data-settings-picker][data-open]:not([data-picker-closing])')) box.replaceChildren();
    var trigger = pickerRow(name);
    if (!trigger || trigger.disabled || !trigger.isConnected) return;
    // Unless the focus went to a layer opened since (an alert).
    var a = document.activeElement;
    if (a && a !== document.body && a.closest && a.closest('[data-slot="alert-dialog-content"]')) return;
    if (a !== trigger) trigger.focus({ preventScroll: true, focusVisible: !!sheet._pickerKey });
  }
  document.addEventListener('dialog-open-change', function (e) {
    var sheet = e.target;
    if (!sheet.matches || !sheet.matches('[data-settings-picker]') || !e.detail || e.detail.open !== false) return;
    // after every listener has had its say (none keeps a picker today)
    setTimeout(function () { if (!e.defaultPrevented) pickerClosing(sheet, keyClose); }, 0);
  });
  var keyClose = false;
  document.addEventListener('keydown', function (e) { keyClose = e.key === 'Escape' || e.key === 'Enter' || e.key === ' '; }, true);
  document.addEventListener('pointerdown', function () { keyClose = false; }, true);
  // A press on a picker that is leaving does nothing, and moves no focus.
  ['pointerdown', 'mousedown', 'dblclick'].forEach(function (type) {
    window.addEventListener(type, function (e) {
      var sheet = e.target && e.target.closest ? e.target.closest('[data-settings-picker][data-picker-closing]') : null;
      if (!sheet) return;
      e.preventDefault();
      e.stopPropagation();
    }, true);
  });
  document.addEventListener('dialog-close', function (e) {
    var sheet = e.target;
    if (!sheet.matches || !sheet.matches('[data-settings-picker]')) return;
    pickerClosing(sheet, keyClose);
    // after modal.js's own focus pass (a task)
    setTimeout(function () { pickerDone(sheet); }, 0);
  });

  // A field's clear button (an input group's [data-clear-field]) empties it
  // and keeps the focus in it.
  document.addEventListener('click', function (e) {
    var clear = e.target.closest ? e.target.closest('[data-clear-field]') : null;
    var group = clear && clear.closest('[data-slot="input-group"]');
    var input = group && group.querySelector('input');
    if (!input) return;
    input.value = '';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.focus();
  });

  // A swap is not a change: a form that lands in the modal region, or is
  // re-rendered after a rejected save, is shown as its object holds it (a
  // stored choice a condition no longer offers is not cleared). A section
  // the server fills again is a change.
  document.addEventListener('htmx:afterSettle', function (e) {
    var t = e.target;
    var whole = !!(t && t.closest && (t.closest('#modal') || (t.matches && t.matches('[data-settings-form]'))) && !(t.hasAttribute && t.hasAttribute('data-dynamic')));
    applyConditions(whole);
    if (whole) applyFills(true);
    nameAllRemoves();
  });
  // This script is deferred and runs ahead of the components' own: a
  // section is reopened by its trigger, which only works once theirs has
  // run, so the restore waits for the document to be done.
  function start() {
    noValidate(document);
    nameAllRemoves();
    applyConditions(true);
    applyFills(true);
    if (window.templ && window.templ.collapsible) {
      restoreSections();
    } else {
      document.addEventListener('DOMContentLoaded', restoreSections);
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', start);
  } else {
    start();
  }
})();
