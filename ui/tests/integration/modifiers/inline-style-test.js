/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { module, test } from 'qunit';
import { setupRenderingTest } from 'ember-qunit';
import { render, settled } from '@ember/test-helpers';
import { hbs } from 'ember-cli-htmlbars';
import { htmlSafe } from '@ember/template';

module('Integration | Modifier | inline-style', function (hooks) {
  setupRenderingTest(hooks);

  test('it applies styles through the CSSOM rather than the style attribute', async function (assert) {
    this.set('style', 'width: 20px; color: red');
    await render(hbs`<div data-test-target {{inline-style this.style}}></div>`);

    const el = this.element.querySelector('[data-test-target]');
    assert.strictEqual(el.style.width, '20px');
    assert.strictEqual(el.style.color, 'red');

    this.set('style', htmlSafe('width: 40px'));
    await settled();
    assert.strictEqual(el.style.width, '40px', 'SafeStrings are supported');
    assert.strictEqual(el.style.color, '', 'Previous styles are replaced');

    this.set('style', null);
    await settled();
    assert.strictEqual(el.style.cssText, '', 'Empty values clear styles');
  });
});
