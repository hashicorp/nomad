/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

/* Mirage fixtures are random so we can't expect a set number of assertions */
import AdapterError from '@ember-data/adapter/error';
import { getPageTitle } from 'ember-page-title/test-support';
import {
  currentURL,
  click,
  triggerEvent,
  waitFor,
  waitUntil,
} from '@ember/test-helpers';
import { module, test } from 'qunit';
import { a11yAudit } from 'ember-a11y-testing/test-support';
import { setupApplicationTest } from 'ember-qunit';
import { setupMirage } from 'ember-cli-mirage/test-support';
import Allocation from 'nomad-ui/tests/pages/allocations/detail';
import moment from 'moment';
import sinon from 'sinon';
import formatHost from 'nomad-ui/utils/format-host';
import faker from 'nomad-ui/mirage/faker';

let job;
let node;
let allocation;

module('Acceptance | allocation detail', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    this.server.create('agent');

    this.server.create('node-pool');
    node = this.server.create('node');
    job = this.server.create('job', {
      groupsCount: 1,
      withGroupServices: true,
      createAllocations: false,
    });
    allocation = this.server.create('allocation', 'withTaskWithPorts', {
      clientStatus: 'running',
    });

    // Make sure the node has an unhealthy driver
    node.update({
      driver: Object.assign(node.drivers, {
        docker: {
          detected: true,
          healthy: false,
        },
      }),
    });

    // Make sure a task for the allocation depends on the unhealthy driver
    this.server.schema.tasks.first().update({
      driver: 'docker',
    });

    await Allocation.visit({ id: allocation.id });
  });

  test('it passes an accessibility audit', async function (assert) {
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
  });

  test('/allocation/:id should name the allocation and link to the corresponding job and node', async function (assert) {
    assert.ok(
      Allocation.title.includes(allocation.name),
      'Allocation name is in the heading',
    );
    assert.deepEqual(
      Allocation.details.job,
      job.name,
      'Job name is in the subheading',
    );
    assert.deepEqual(
      Allocation.details.client,
      node.id.split('-')[0],
      'Node short id is in the subheading',
    );
    assert.ok(Allocation.execButton.isPresent);

    assert.ok(getPageTitle().includes(`Allocation ${allocation.name} `));

    await Allocation.details.visitJob();
    assert.deepEqual(
      currentURL(),
      `/jobs/${job.id}@default`,
      'Job link navigates to the job',
    );

    await Allocation.visit({ id: allocation.id });

    await Allocation.details.visitClient();
    assert.deepEqual(
      currentURL(),
      `/clients/${node.id}`,
      'Client link navigates to the client',
    );
  });

  test('/allocation/:id shows max run deadline for batch allocations that have one configured', async function (assert) {
    const maxRunDuration = 10 * 60 * 1000000000;
    const startedAt = new Date('2025-01-02T03:04:05Z');
    const expectedDeadline = new Date(
      startedAt.getTime() + maxRunDuration / 1000000,
    );

    const batchJob = this.server.create('job', {
      groupsCount: 1,
      withGroupServices: true,
      createAllocations: false,
      type: 'batch',
    });
    const taskGroup = this.server.db.taskGroups.findBy({ jobId: batchJob.id });
    this.server.db.taskGroups.update(taskGroup.id, { maxRunDuration });

    const batchAllocation = this.server.create(
      'allocation',
      'withTaskWithPorts',
      {
        clientStatus: 'running',
        jobId: batchJob.id,
        taskGroup: taskGroup.name,
      },
    );

    this.server.db.taskStates
      .where({ allocationId: batchAllocation.id })
      .forEach((taskState) => {
        this.server.db.taskStates.update(taskState.id, {
          state: 'running',
          startedAt,
        });
      });

    await Allocation.visit({ id: batchAllocation.id });

    assert.equal(
      Allocation.details.maxRunDeadlineTooltip,
      moment(expectedDeadline).format("MMM DD, 'YY HH:mm:ss ZZ"),
      'Allocation details show the computed max run deadline',
    );
  });

  test('/allocation/:id should include resource utilization graphs', async function (assert) {
    assert.deepEqual(
      Allocation.resourceCharts.length,
      2,
      'Two resource utilization graphs',
    );
    assert.deepEqual(
      Allocation.resourceCharts.objectAt(0).name,
      'CPU',
      'First chart is CPU',
    );
    assert.deepEqual(
      Allocation.resourceCharts.objectAt(1).name,
      'Memory',
      'Second chart is Memory',
    );
  });

  test('/allocation/:id should present task lifecycles', async function (assert) {
    const job = this.server.create('job', {
      groupsCount: 1,
      groupAllocCount: 6,
      withGroupServices: true,
      createAllocations: false,
    });

    const allocation = this.server.create('allocation', 'withTaskWithPorts', {
      clientStatus: 'running',
      jobId: job.id,
    });

    await Allocation.visit({ id: allocation.id });

    assert.ok(Allocation.lifecycleChart.isPresent);
    assert.deepEqual(Allocation.lifecycleChart.title, 'Task Lifecycle Status');
    assert.deepEqual(Allocation.lifecycleChart.phases.length, 4);
    assert.deepEqual(Allocation.lifecycleChart.tasks.length, 6);

    await Allocation.lifecycleChart.tasks[0].visit();

    const prestartEphemeralTask = this.server.db.taskStates
      .where({ allocationId: allocation.id })
      .sortBy('name')
      .find((taskState) => {
        const task = this.server.db.tasks.findBy({ name: taskState.name });
        return (
          task.Lifecycle &&
          task.Lifecycle.Hook === 'prestart' &&
          !task.Lifecycle.Sidecar
        );
      });

    assert.deepEqual(
      currentURL(),
      `/allocations/${allocation.id}/${prestartEphemeralTask.name}`,
    );
  });

  test('/allocation/:id should list all tasks for the allocation', async function (assert) {
    assert.deepEqual(
      Allocation.tasks.length,
      this.server.db.taskStates.where({ allocationId: allocation.id }).length,
      'Table lists all tasks',
    );
    assert.notOk(Allocation.isEmpty, 'Task table empty state is not shown');
  });

  test('each task row should list high-level information for the task', async function (assert) {
    const job = this.server.create('job', {
      groupsCount: 1,
      groupAllocCount: 3,
      withGroupServices: true,
      createAllocations: false,
    });

    const allocation = this.server.create('allocation', 'withTaskWithPorts', {
      clientStatus: 'running',
      jobId: job.id,
    });

    const taskGroup = this.server.schema.taskGroups.where({
      jobId: allocation.jobId,
      name: allocation.taskGroup,
    }).models[0];

    // Set the expected task states.
    const states = ['running', 'pending', 'dead'];
    this.server.db.taskStates
      .where({ allocationId: allocation.id })
      .sortBy('name')
      .forEach((task, i) => {
        this.server.db.taskStates.update(task.id, { state: states[i] });
      });

    await Allocation.visit({ id: allocation.id });

    Allocation.tasks.forEach((taskRow, i) => {
      const task = this.server.db.taskStates
        .where({ allocationId: allocation.id })
        .sortBy('name')[i];
      const events = this.server.db.taskEvents.where({ taskStateId: task.id });
      const event = events[events.length - 1];

      const jobTask = taskGroup.tasks.models.find((m) => m.name === task.name);
      const volumes = jobTask.volumeMounts.map((volume) => ({
        name: volume.Volume,
        source: taskGroup.volumes[volume.Volume].Source,
      }));

      assert.deepEqual(taskRow.name, task.name, 'Name');
      assert.deepEqual(taskRow.state, task.state, 'State');
      assert.deepEqual(taskRow.message, event.displayMessage, 'Event Message');
      assert.deepEqual(
        taskRow.time,
        moment(event.time / 1000000).format("MMM DD, 'YY HH:mm:ss ZZ"),
        'Event Time',
      );

      const expectStats = task.state === 'running';
      assert.deepEqual(taskRow.hasCpuMetrics, expectStats, 'CPU metrics');
      assert.deepEqual(taskRow.hasMemoryMetrics, expectStats, 'Memory metrics');

      const volumesText = taskRow.volumes;
      volumes.forEach((volume) => {
        assert.ok(
          volumesText.includes(volume.name),
          `Found label ${volume.name}`,
        );
        assert.ok(
          volumesText.includes(volume.source),
          `Found value ${volume.source}`,
        );
      });
    });
  });

  test('each task row should link to the task detail page', async function (assert) {
    const task = this.server.db.taskStates
      .where({ allocationId: allocation.id })
      .sortBy('name')[0];

    await Allocation.tasks.objectAt(0).clickLink();

    // Make sure the allocation is pending in order to ensure there are no tasks
    assert.deepEqual(
      currentURL(),
      `/allocations/${allocation.id}/${task.name}`,
      'Task name in task row links to task detail',
    );

    await Allocation.visit({ id: allocation.id });
    await Allocation.tasks.objectAt(0).clickRow();

    assert.deepEqual(
      currentURL(),
      `/allocations/${allocation.id}/${task.name}`,
      'Task row links to task detail',
    );
  });

  test('tasks with an unhealthy driver have a warning icon', async function (assert) {
    assert.ok(
      Allocation.firstUnhealthyTask().hasUnhealthyDriver,
      'Warning is shown',
    );
  });

  test('proxy task has a proxy tag', async function (assert) {
    // Must create a new job as existing one has loaded and it contains the tasks
    job = this.server.create('job', {
      groupsCount: 1,
      withGroupServices: true,
      createAllocations: false,
    });

    allocation = this.server.create('allocation', 'withTaskWithPorts', {
      clientStatus: 'running',
      jobId: job.id,
    });

    const taskState = allocation.taskStates.models.sortBy('name')[0];
    const task = this.server.schema.tasks.findBy({ name: taskState.name });
    task.update('kind', 'connect-proxy:task');
    task.save();

    await Allocation.visit({ id: allocation.id });

    assert.ok(Allocation.tasks[0].hasProxyTag);
  });

  test('when there are no tasks, an empty state is shown', async function (assert) {
    allocation = this.server.create('allocation');
    allocation.update({
      taskStateIds: [],
      taskResourceIds: [],
    });
    await Allocation.visit({ id: allocation.id });

    assert.ok(Allocation.isEmpty, 'Task table empty state is shown');
  });

  test('when the allocation has not been rescheduled, the reschedule events section is not rendered', async function (assert) {
    assert.notOk(
      Allocation.hasRescheduleEvents,
      'Reschedule Events section exists',
    );
  });

  test('ports are listed', async function (assert) {
    const allServerPorts = allocation.taskResources.models[0].resources.Ports;

    allServerPorts.sortBy('Label').forEach((serverPort, index) => {
      const renderedPort = Allocation.ports[index];

      assert.strictEqual(renderedPort.name, serverPort.Label);
      assert.strictEqual(Number(renderedPort.to), serverPort.To);
      assert.deepEqual(
        renderedPort.address,
        formatHost(serverPort.HostIP, serverPort.Value),
      );
    });
  });

  test('services are listed', async function (assert) {
    const taskGroup = this.server.schema.taskGroups.findBy({
      name: allocation.taskGroup,
    });

    assert.deepEqual(Allocation.services.length, taskGroup.services.length);

    taskGroup.services.models.sortBy('name').forEach((serverService, index) => {
      const renderedService = Allocation.services[index];

      assert.deepEqual(renderedService.name, serverService.name);
      assert.deepEqual(renderedService.port, serverService.portLabel);
      assert.deepEqual(
        renderedService.tags,
        (serverService.tags || []).join(' '),
      );
    });
  });

  test('when the allocation is not found, an error message is shown, but the URL persists', async function (assert) {
    await Allocation.visit({ id: 'not-a-real-allocation' });

    assert.deepEqual(
      this.server.pretender.handledRequests
        .filter((request) => !request.url.includes('policy'))
        .find((request) => request.status === 404).url,
      '/v1/allocation/not-a-real-allocation',
      'A request to the nonexistent allocation is made',
    );
    assert.deepEqual(
      currentURL(),
      '/allocations/not-a-real-allocation',
      'The URL persists',
    );
    assert.ok(Allocation.error.isShown, 'Error message is shown');
    assert.deepEqual(
      Allocation.error.title,
      'Not Found',
      'Error message is for 404',
    );
  });

  test('allocation can be stopped', async function (assert) {
    await Allocation.stop.idle();
    await Allocation.stop.confirm();

    assert.deepEqual(
      this.server.pretender.handledRequests
        .filter((request) => !request.url.includes('fuzzy'))
        .find((request) => request.method === 'POST').url,
      `/v1/allocation/${allocation.id}/stop`,
      'Stop request is made for the allocation',
    );
  });

  test('allocation can be restarted', async function (assert) {
    await waitUntil(() => !Allocation.restartAll.isDisabled);
    await Allocation.restartAll.idle();
    await waitUntil(() => !Allocation.restart.isDisabled);
    await Allocation.restart.idle();
    await Allocation.restart.confirm();

    assert.deepEqual(
      this.server.pretender.handledRequests.find(
        (request) => request.method === 'PUT',
      ).url,
      `/v1/client/allocation/${allocation.id}/restart`,
      'Restart request is made for the allocation',
    );

    await waitUntil(() => !Allocation.restart.isDisabled);
    await Allocation.restart.idle();
    await waitUntil(() => !Allocation.restartAll.isDisabled);
    await Allocation.restartAll.idle();
    await Allocation.restartAll.confirm();

    assert.ok(
      this.server.pretender.handledRequests.filter(
        (request) => request.requestBody === JSON.stringify({ AllTasks: true }),
      ).length,
      'Restart all tasks request is made for the allocation',
    );
  });

  test('while an allocation is being restarted, the stop button is disabled', async function (assert) {
    this.server.pretender.post(
      '/v1/allocation/:id/stop',
      () => [204, {}, ''],
      true,
    );

    await Allocation.stop.idle();

    // Start the stop process without awaiting — pretender holds the request
    const stopping = Allocation.stop.confirm();

    // Wait for the idle button to reappear (setToIdle runs synchronously on confirm click)
    await waitFor('[data-test-stop] [data-test-idle-button]');

    assert.ok(Allocation.stop.isDisabled, 'Stop is disabled');
    assert.ok(Allocation.restart.isDisabled, 'Restart is disabled');
    assert.ok(Allocation.restartAll.isDisabled, 'Restart All is disabled');

    // Resolve the held request so settled() can complete
    this.server.pretender.resolve(
      this.server.pretender.requestReferences[0].request,
    );
    await stopping;
  });

  test('if stopping or restarting fails, an error message is shown', async function (assert) {
    this.server.pretender.post('/v1/allocation/:id/stop', () => [403, {}, '']);

    await waitUntil(() => !Allocation.stop.isDisabled);
    await Allocation.stop.idle();
    await Allocation.stop.confirm();
    await waitUntil(() => Allocation.inlineError.isShown);

    assert.ok(Allocation.inlineError.isShown, 'Inline error is shown');
    assert.ok(
      Allocation.inlineError.title.includes('Could Not Stop Allocation'),
      'Title is descriptive',
    );
    assert.ok(
      /ACL token.+?allocation lifecycle|not signed in.+sign in to perform this action/i.test(
        Allocation.inlineError.message,
      ),
      'Message mentions ACL permissions or sign-in guidance',
    );

    await Allocation.inlineError.dismiss();

    assert.notOk(
      Allocation.inlineError.isShown,
      'Inline error is no longer shown',
    );
  });

  test('when navigating to an allocation, if the allocation no longer exists it does a redirect to previous page', async function (assert) {
    await click('[data-test-breadcrumb="jobs.job.index"]');
    await click('[data-test-tab="allocations"] > a');

    const component = this.owner.lookup('component:allocation-row');
    const router = this.owner.lookup('service:router');
    const allocRoute = this.owner.lookup('route:allocations.allocation');
    const originalMethod = allocRoute.goBackToReferrer;
    allocRoute.goBackToReferrer = () => {
      assert.step('Transition dispatched.');
      router.transitionTo('jobs.job.allocations');
    };

    component.onClick = () =>
      router.transitionTo('allocations.allocation', 'aaa');

    this.server.get('/allocation/:id', function () {
      return new AdapterError([
        {
          detail: `alloc not found`,
          status: 404,
        },
      ]);
    });

    component.onClick();

    await waitFor('.flash-message.alert-critical');

    assert.verifySteps(['Transition dispatched.']);
    assert
      .dom('.flash-message.alert-critical')
      .exists('A toast error message pops up.');

    // Clean-up
    allocRoute.goBackToReferrer = originalMethod;
  });
});

module('Acceptance | allocation detail (exec)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    const managementToken = this.server.create('token', { type: 'management' });
    window.localStorage.nomadTokenSecret = managementToken.secretId;

    this.server.create('agent');
    this.server.create('node-pool');
    this.server.create('node');
    this.server.create('job', { groupsCount: 1, createAllocations: false });
    allocation = this.server.create('allocation', { clientStatus: 'running' });
  });

  hooks.afterEach(function () {
    window.localStorage.removeItem('nomadTokenSecret');
  });

  test('the exec button opens a session for this allocation', async function (assert) {
    const openStub = sinon.stub(window, 'open');

    try {
      await Allocation.visit({ id: allocation.id });
      await click('[data-test-exec-button]');

      assert.ok(openStub.calledOnce, 'Exec opens a window');
      const url = new URL(openStub.firstCall.args[0], window.location.origin);
      assert.strictEqual(
        url.searchParams.get('allocation'),
        allocation.id.split('-')[0],
        'The exec URL names this allocation',
      );
    } finally {
      openStub.restore();
    }
  });
});

module('Acceptance | allocation detail (rescheduled)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    this.server.create('agent');

    this.server.create('node-pool');
    node = this.server.create('node');
    job = this.server.create('job', { createAllocations: false });
    allocation = this.server.create('allocation', 'rescheduled');

    await Allocation.visit({ id: allocation.id });
  });

  test('when the allocation has been rescheduled, the reschedule events section is rendered', async function (assert) {
    assert.ok(
      Allocation.hasRescheduleEvents,
      'Reschedule Events section exists',
    );
  });
});

module('Acceptance | allocation detail (not running)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    this.server.create('agent');

    this.server.create('node-pool');
    node = this.server.create('node');
    job = this.server.create('job', { createAllocations: false });
    allocation = this.server.create('allocation', { clientStatus: 'pending' });

    await Allocation.visit({ id: allocation.id });
  });

  test('when the allocation is not running, the utilization graphs are replaced by an empty message', async function (assert) {
    assert.deepEqual(Allocation.resourceCharts.length, 0, 'No resource charts');
    assert.deepEqual(
      Allocation.resourceEmptyMessage,
      "Allocation isn't running",
      'Empty message is appropriate',
    );
  });

  test('the exec and stop/restart buttons are absent', async function (assert) {
    assert.notOk(Allocation.execButton.isPresent);
    assert.notOk(Allocation.stop.isPresent);
    assert.notOk(Allocation.restart.isPresent);
    assert.notOk(Allocation.restartAll.isPresent);
  });
});

module('Acceptance | allocation detail (preemptions)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    this.server.create('agent');
    this.server.create('node-pool');
    node = this.server.create('node');
    job = this.server.create('job', { createAllocations: false });
  });

  test('shows a dedicated section to the allocation that preempted this allocation', async function (assert) {
    allocation = this.server.create('allocation', 'preempted');
    const preempter = this.server.schema.find(
      'allocation',
      allocation.preemptedByAllocation,
    );
    const preempterJob = this.server.schema.find('job', preempter.jobId);
    const preempterClient = this.server.schema.find('node', preempter.nodeId);

    await Allocation.visit({ id: allocation.id });
    assert.ok(Allocation.wasPreempted, 'Preempted allocation section is shown');
    assert.deepEqual(
      Allocation.preempter.status,
      preempter.clientStatus,
      'Preempter status matches',
    );
    assert.deepEqual(
      Allocation.preempter.name,
      preempter.name,
      'Preempter name matches',
    );
    assert.deepEqual(
      Allocation.preempter.priority,
      String(preempterJob.priority),
      'Preempter priority matches',
    );

    await Allocation.preempter.visit();
    assert.deepEqual(
      currentURL(),
      `/allocations/${preempter.id}`,
      'Clicking the preempter id navigates to the preempter allocation detail page',
    );

    await Allocation.visit({ id: allocation.id });

    await Allocation.preempter.visitJob();
    assert.deepEqual(
      currentURL(),
      `/jobs/${preempterJob.id}@default`,
      'Clicking the preempter job link navigates to the preempter job page',
    );

    await Allocation.visit({ id: allocation.id });
    await Allocation.preempter.visitClient();
    assert.deepEqual(
      currentURL(),
      `/clients/${preempterClient.id}`,
      'Clicking the preempter client link navigates to the preempter client page',
    );
  });

  test('shows a dedicated section to the allocations this allocation preempted', async function (assert) {
    allocation = this.server.create('allocation', 'preempter');
    await Allocation.visit({ id: allocation.id });
    assert.ok(
      Allocation.preempted,
      'The allocations this allocation preempted are shown',
    );
  });

  test('each preempted allocation in the table lists basic allocation information', async function (assert) {
    allocation = this.server.create('allocation', 'preempter');
    await Allocation.visit({ id: allocation.id });

    const preemption = allocation.preemptedAllocations
      .map((id) => this.server.schema.find('allocation', id))
      .sortBy('modifyIndex')
      .reverse()[0];
    const preemptionRow = Allocation.preemptions.objectAt(0);

    assert.deepEqual(
      Allocation.preemptions.length,
      allocation.preemptedAllocations.length,
      'The preemptions table has a row for each preempted allocation',
    );

    assert.deepEqual(
      preemptionRow.shortId,
      preemption.id.split('-')[0],
      'Preemption short id',
    );
    assert.deepEqual(
      preemptionRow.createTime,
      moment(preemption.createTime / 1000000).format('MMM DD HH:mm:ss ZZ'),
      'Preemption create time',
    );
    assert.deepEqual(
      preemptionRow.modifyTime,
      moment(preemption.modifyTime / 1000000).fromNow(),
      'Preemption modify time',
    );
    assert.deepEqual(
      preemptionRow.status,
      preemption.clientStatus,
      'Client status',
    );
    assert.deepEqual(
      Number(preemptionRow.jobVersion),
      preemption.jobVersion,
      'Job Version',
    );
    assert.deepEqual(
      preemptionRow.client,
      this.server.db.nodes.find(preemption.nodeId).id.split('-')[0],
      'Node ID',
    );

    await preemptionRow.visitClient();
    assert.deepEqual(
      currentURL(),
      `/clients/${preemption.nodeId}`,
      'Node links to node page',
    );
  });

  test('when an allocation both preempted allocations and was preempted itself, both preemptions sections are shown', async function (assert) {
    allocation = this.server.create('allocation', 'preempter', 'preempted');
    await Allocation.visit({ id: allocation.id });
    assert.ok(
      Allocation.preempted,
      'The allocations this allocation preempted are shown',
    );
    assert.ok(Allocation.wasPreempted, 'Preempted allocation section is shown');
  });
});

module('Acceptance | allocation detail (services)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(async function () {
    this.server.create('feature', { name: 'Dynamic Application Sizing' });
    this.server.createList('agent', 3, 'withConsulLink', 'withVaultLink');
    this.server.createList('node-pool', 3);
    this.server.createList('node', 5);
    this.server.createList('job', 1, { createRecommendations: true });
    const job = this.server.create('job', {
      withGroupServices: true,
      withTaskServices: true,
      name: 'Service-haver',
      id: 'service-haver',
      namespaceId: 'default',
    });

    const runningAlloc = this.server.create('allocation', {
      jobId: job.id,
      forceRunningClientStatus: true,
      clientStatus: 'running',
    });
    const otherAlloc = this.server.db.allocations.reject(
      (j) => j.jobId !== job.id,
    );

    this.server.db.serviceFragments.update({
      healthChecks: [
        {
          Status: 'success',
          Check: 'check1',
          Timestamp: 99,
          Alloc: runningAlloc.id,
        },
        {
          Status: 'failure',
          Check: 'check2',
          Output: 'One',
          propThatDoesntMatter:
            'this object will be ignored, since it shared a Check name with a later one.',
          Timestamp: 98,
          Alloc: runningAlloc.id,
        },
        {
          Status: 'success',
          Check: 'check2',
          Output: 'Two',
          Timestamp: 99,
          Alloc: runningAlloc.id,
        },
        {
          Status: 'failure',
          Check: 'check3',
          Output: 'Oh no!',
          Timestamp: 99,
          Alloc: runningAlloc.id,
        },
        {
          Status: 'success',
          Check: 'check3',
          Output: 'Wont be seen',
          propThatDoesntMatter:
            'this object will be ignored, in spite of its later timestamp, since it exists on a different alloc',
          Timestamp: 100,
          Alloc: otherAlloc.id,
        },
      ],
    });
  });

  test('Allocation has a list of services with active checks', async function (assert) {
    faker.seed(1);
    const runningAlloc = this.server.db.allocations.findBy({
      jobId: 'service-haver',
      forceRunningClientStatus: true,
      clientStatus: 'running',
    });
    await Allocation.visit({ id: runningAlloc.id });
    assert.dom('[data-test-service]').exists();
    assert.dom('.service-sidebar').exists();
    assert.dom('.service-sidebar').doesNotHaveClass('open');
    assert
      .dom('[data-test-service-status-bar]')
      .exists('At least one allocation has service health');

    await click('[data-test-service-status-bar]');
    assert.dom('.service-sidebar').hasClass('open');
    assert
      .dom('table.health-checks tr[data-service-health="success"]')
      .exists({ count: 2 }, 'Two successful health checks');
    assert
      .dom('table.health-checks tr[data-service-health="failure"]')
      .exists({ count: 1 }, 'One failing health check');
    assert
      .dom(
        'table.health-checks tr[data-service-health="failure"] td.service-output',
      )
      .containsText('Oh no!');

    await triggerEvent('.page-layout', 'keydown', { key: 'Escape' });
    assert.dom('.service-sidebar').doesNotHaveClass('open');
  });
});
