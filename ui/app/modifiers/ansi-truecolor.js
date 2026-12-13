/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { modifier } from 'ember-modifier';

// Anser's class-based output can't express 24-bit colours as classes, so it
// emits them as data attributes. Apply them through the CSSOM, which is
// allowed by a Content-Security-Policy without style-src 'unsafe-inline'.
// Anser can leave a stale data attribute on later non-truecolor spans, so
// only trust it alongside the matching ansi-truecolor-* class.
export default modifier(function ansiTruecolor(element, [output]) {
  if (!output) return;

  for (const span of element.querySelectorAll('.ansi-truecolor-fg')) {
    span.style.color = `rgb(${span.dataset.ansiTruecolorFg})`;
  }
  for (const span of element.querySelectorAll('.ansi-truecolor-bg')) {
    span.style.backgroundColor = `rgb(${span.dataset.ansiTruecolorBg})`;
  }
});
