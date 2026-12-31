// Pendant of React mount and unmount. A Base UI part mounts when React renders
// it and unmounts when React removes it, and a portaled part stays mounted as
// long as the element that rendered it. Here one MutationObserver does that
// for every component: init(el) runs once when an element matching the
// selector appears, destroy(el) once when it is gone. A batch of mutations
// costs what it changed, not the size of the document.
(function () {
  "use strict";

  const components = [];

  // A portaled subtree lives as long as its declaration site (portal owner),
  // like React unmounts a portal with the component that rendered it. An
  // owner declares one portal node: a re-render that puts a new one in its
  // place (a morph that keeps the owner) unmounts the one portaled before.
  function mounted(el) {
    if (!el.isConnected) return false;
    for (let node = el; node; node = node.parentElement) {
      const owner = node._templPortalOwner;
      if (owner && (!mounted(owner) || replaced(node, owner))) return false;
    }
    return true;
  }

  function replaced(node, owner) {
    const declared = owner.querySelector(":scope > [data-base-ui-portal]");
    return !!declared && declared !== node;
  }

  // A component tracks the elements it initialised, and keeps as pending the
  // ones that match its selector but are not mounted: they can mount again
  // without being added to the document, when the portal node that replaced
  // theirs goes, or their owner comes back.
  function sync(component) {
    if (component.check) {
      component.check = false;
      for (const el of component.elements) {
        if (mounted(el)) continue;
        component.elements.delete(el);
        component.destroy?.(el);
        if (el.isConnected) component.pending.add(el);
      }
    }
    if (component.sweep) {
      component.sweep = false;
      for (const el of document.querySelectorAll(component.selector)) queue(component, el);
    }
    // Removed elements drop out first: they have no document order.
    for (const el of component.pending) {
      if (!el.isConnected) component.pending.delete(el);
    }
    for (const el of [...component.pending].sort(documentOrder)) {
      if (!el.matches(component.selector)) {
        component.pending.delete(el);
        continue;
      }
      if (!mounted(el)) continue;
      component.pending.delete(el);
      component.elements.add(el);
      component.init?.(el);
    }
  }

  function queue(component, el) {
    if (!component.elements.has(el)) component.pending.add(el);
  }

  function documentOrder(a, b) {
    return a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1;
  }

  // collect queues what a batch added, and the elements whose children it
  // changed, for every component before any init runs.
  function collect(records) {
    const changed = new Set();
    const added = new Set();
    // A tracked element unmounts only when an element leaves the document or
    // an owner gets a portal node, so only such a batch checks them.
    let check = false;
    for (const record of records) {
      if (record.target.nodeType === Node.ELEMENT_NODE) changed.add(record.target);
      for (const node of record.addedNodes) {
        if (node.nodeType !== Node.ELEMENT_NODE) continue;
        if (node.matches("[data-base-ui-portal]")) check = true;
        if (node.isConnected) added.add(node);
      }
      for (const node of record.removedNodes) {
        if (node.nodeType === Node.ELEMENT_NODE) check = true;
      }
    }
    for (const component of components) {
      if (check) component.check = true;
      for (const el of changed) {
        if (el.matches(component.selector)) queue(component, el);
      }
      for (const node of added) {
        if (within(node, added)) continue;
        if (node.matches(component.selector)) queue(component, node);
        for (const el of node.querySelectorAll(component.selector)) queue(component, el);
      }
    }
  }

  // within reports whether an ancestor of node is in the set, so its subtree
  // is searched already.
  function within(node, set) {
    for (let parent = node.parentElement; parent; parent = parent.parentElement) {
      if (set.has(parent)) return true;
    }
    return false;
  }

  // An element can also start to match through an attribute alone, or through
  // a selector that looks past the element and its ancestors. A sweep of the
  // whole document picks those up, at most once per SWEEP_DELAY.
  const SWEEP_DELAY = 250;
  let sweepTimer = 0;

  function sweep() {
    sweepTimer = 0;
    for (const component of components) component.sweep = component.check = true;
    components.forEach(sync);
  }

  // register(selector, { init, destroy }) wires every matching element that
  // is in the document now and every one that appears later.
  function register(selector, { init, destroy } = {}) {
    const component = { selector, init, destroy, elements: new Set(), pending: new Set(), sweep: true, check: false };
    components.push(component);
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", () => {
        component.sweep = true;
        sync(component);
      });
    } else sync(component);
  }

  new MutationObserver((records) => {
    if (!sweepTimer) sweepTimer = setTimeout(sweep, SWEEP_DELAY);
    collect(records);
    components.forEach(sync);
  }).observe(document.documentElement, { childList: true, subtree: true });

  window.templ = window.templ || {};
  window.templ.lifecycle = { register };
})();
