/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { module, test } from 'qunit';
import { setupRenderingTest } from 'ember-qunit';
import { render } from '@ember/test-helpers';
import { hbs } from 'ember-cli-htmlbars';
import { htmlSafe } from '@ember/template';
import Anser from 'anser';

module('Integration | Modifier | ansi-truecolor', function (hooks) {
  setupRenderingTest(hooks);

  test('it colours 24-bit ANSI spans and ignores stale data attributes', async function (assert) {
    this.set(
      'output',
      htmlSafe(
        Anser.ansiToHtml(
          '\x1b[38;2;10;20;30;48;2;40;50;60mtrue\x1b[0m\n\x1b[31mred\x1b[0m',
          { use_classes: true },
        ),
      ),
    );
    await render(
      hbs`<code {{ansi-truecolor this.output}}>{{this.output}}</code>`,
    );

    const truecolor = this.element.querySelector('.ansi-truecolor-fg');
    assert.strictEqual(truecolor.style.color, 'rgb(10, 20, 30)');
    assert.strictEqual(truecolor.style.backgroundColor, 'rgb(40, 50, 60)');

    const red = this.element.querySelector('.ansi-red-fg');
    assert.strictEqual(
      red.style.color,
      '',
      'Spans without an ansi-truecolor class are left to the stylesheet',
    );
  });
});
