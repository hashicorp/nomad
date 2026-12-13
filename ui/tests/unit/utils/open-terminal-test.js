/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { module, test } from 'qunit';
import sinon from 'sinon';
import { Terminal } from 'xterm';
import openTerminal from 'nomad-ui/utils/open-terminal';

const nextFrame = () =>
  new Promise((resolve) => requestAnimationFrame(resolve));

module('Unit | Utility | open-terminal', function (hooks) {
  hooks.beforeEach(function () {
    this.parent = document.createElement('div');
    document.querySelector('#ember-testing').appendChild(this.parent);
    this.terminal = new Terminal();
    this.sheetsBefore = document.adoptedStyleSheets.length;
  });

  hooks.afterEach(async function () {
    sinon.restore();
    // xterm's open() schedules an uncancellable timeout, then animation frame,
    // that throw if the terminal has already been disposed, so let them run.
    await new Promise((resolve) => setTimeout(resolve));
    await nextFrame();
    await nextFrame();
    this.terminal.dispose();
    this.parent.remove();
  });

  test('it styles the terminal through constructed stylesheets instead of <style> elements', function (assert) {
    const cleanup = openTerminal(this.terminal, this.parent);

    assert.dom('style', this.parent).doesNotExist();
    const css = document.adoptedStyleSheets
      .slice(this.sheetsBefore)
      .flatMap((sheet) => [...sheet.cssRules].map((rule) => rule.cssText))
      .join('\n');
    assert.ok(
      css.includes('.xterm-dom-renderer-owner'),
      'xterm theme and dimension styles are adopted',
    );
    assert.strictEqual(
      document.createElement,
      Document.prototype.createElement,
      'document.createElement is restored',
    );

    cleanup();
    assert.strictEqual(
      document.adoptedStyleSheets.length,
      this.sheetsBefore,
      'Stylesheets are removed on cleanup',
    );
  });

  test('it applies 24-bit colours without style attributes', async function (assert) {
    const setAttribute = sinon.spy(Element.prototype, 'setAttribute');
    const cleanup = openTerminal(this.terminal, this.parent);

    await new Promise((resolve) =>
      this.terminal.write('\x1b[38;2;255;0;255mtruecolor\x1b[0m', resolve),
    );
    await nextFrame();
    await nextFrame();

    const span = [...this.parent.querySelectorAll('.xterm-rows span')].find(
      (el) => el.textContent === 'truecolor',
    );
    assert.strictEqual(span?.style.color, 'rgb(255, 0, 255)');
    assert.notOk(
      setAttribute.calledWith('style'),
      'No style attributes are set',
    );

    cleanup();
  });
});
