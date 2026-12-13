/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { modifier } from 'ember-modifier';

// Applies a CSS declaration string through the CSSOM rather than the style
// attribute, so it is allowed by a Content-Security-Policy without
// style-src 'unsafe-inline'.
export default modifier(function inlineStyle(element, [style]) {
  element.style.cssText = style ? String(style) : '';
});
