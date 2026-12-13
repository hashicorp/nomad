/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

// xterm's DOM renderer injects <style> elements and, for 24-bit colours, style
// attributes, which a Content-Security-Policy without style-src 'unsafe-inline'
// blocks. This opens the terminal with those styles applied through the CSSOM
// instead. It relies on xterm internals that open-terminal-test.js verifies.
//
// Returns a function that removes the terminal's stylesheets.
export default function openTerminal(terminal, parent) {
  const sheets = [];

  // open() synchronously creates the renderer's <style> elements, so swap them
  // for inert placeholders whose CSS goes into constructed stylesheets.
  const createElement = document.createElement;
  document.createElement = function (tagName, options) {
    if (tagName !== 'style') {
      return createElement.call(this, tagName, options);
    }
    const sheet = new CSSStyleSheet();
    sheets.push(sheet);
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];

    const placeholder = document.createComment('xterm styles');
    Object.defineProperty(placeholder, 'textContent', {
      set(css) {
        sheet.replaceSync(css);
      },
    });
    return placeholder;
  };
  try {
    terminal.open(parent);
  } finally {
    document.createElement = createElement;
  }

  const rowFactory =
    terminal._core?._renderService?._renderer?.value?._rowFactory;
  if (rowFactory) {
    rowFactory._addStyle = (element, style) => {
      element.style.cssText += `${style};`;
    };
  }

  return () => {
    document.adoptedStyleSheets = document.adoptedStyleSheets.filter(
      (sheet) => !sheets.includes(sheet),
    );
  };
}
