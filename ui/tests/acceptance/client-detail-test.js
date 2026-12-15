/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

/* Mirage fixtures are random so we can't expect a set number of assertions */
import { getPageTitle } from 'ember-page-title/test-support';
import {
  currentURL,
  waitUntil,
  settled,
  click,
  fillIn,
  triggerEvent,
  findAll,
} from '@ember/test-helpers';
import { module, test } from 'qunit';
import { a11yAudit } from 'ember-a11y-testing/test-support';
import { setupApplicationTest } from 'ember-qunit';
import { setupMirage } from 'ember-cli-mirage/test-support';
import { formatBytes, formatHertz } from 'nomad-ui/utils/units';
import moment from 'moment';
import ClientDetail from 'nomad-ui/tests/pages/clients/detail';
import Clients from 'nomad-ui/tests/pages/clients/list';
import Jobs from 'nomad-ui/tests/pages/jobs/list';
import Layout from 'nomad-ui/tests/pages/layout';

let node;
let managementToken;
let clientToken;

const wasPreemptedFilter = (allocation) => !!allocation.preemptedByAllocation;

function nonSearchPOSTS(server) {
  return server.pretender.handledRequests
    .filter((request) => !request.url.includes('fuzzy'))
    .filter((request) => request.method === 'POST');
}

module('Acceptance | client detail', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(function () {
    window.localStorage.clear();

    this.server.create('node-pool');
    this.server.create('node', 'forceIPv4', {
      schedulingEligibility: 'eligible',
    });
    node = this.server.db.nodes[0];

    managementToken = this.server.create('token');
    clientToken = this.server.create('token');

    window.localStorage.nomadTokenSecret = managementToken.secretId;

    // Related models
    this.server.create('agent');
    this.server.create('job', { createAllocations: false });
    this.server.createList('allocation', 3);
    this.server.create('allocation', 'preempted');

    // Force all allocations into the running state so now allocation rows are missing
    // CPU/Mem runtime metrics
    this.server.schema.allocations.all().models.forEach((allocation) => {
      allocation.update({ clientStatus: 'running' });
    });
  });

  test('it passes an accessibility audit', async function (assert) {
    await ClientDetail.visit({ id: node.id });
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
  });

  test('/clients/:id should have a breadcrumb trail linking back to clients', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.ok(getPageTitle().includes(`Client ${node.name}`));

    assert.deepEqual(
      Layout.breadcrumbFor('clients.index').text,
      'Clients',
      'First breadcrumb says clients',
    );
    assert.deepEqual(
      Layout.breadcrumbFor('clients.client').text,
      `Client ${node.id.split('-')[0]}`,
      'Second breadcrumb is a titled breadcrumb saying the node short id',
    );
    await Layout.breadcrumbFor('clients.index').visit();
    assert.deepEqual(
      currentURL(),
      '/clients',
      'First breadcrumb links back to clients',
    );
  });

  test('/clients/:id should list immediate details for the node in the title', async function (assert) {
    node = this.server.create('node', 'forceIPv4', {
      schedulingEligibility: 'eligible',
      drain: false,
    });

    await ClientDetail.visit({ id: node.id });

    assert.ok(ClientDetail.title.includes(node.name), 'Title includes name');
    assert.ok(ClientDetail.clientId.includes(node.id), 'Title includes id');
    assert.deepEqual(
      ClientDetail.statusLight.objectAt(0).id,
      node.status,
      'Title includes status light',
    );
  });

  test('/clients/:id should list additional detail for the node below the title', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.ok(
      ClientDetail.statusDefinition.includes(node.status),
      'Status is in additional details',
    );
    assert.ok(
      ClientDetail.statusDecorationClass.includes(`node-${node.status}`),
      'Status is decorated with a status class',
    );
    assert.ok(
      ClientDetail.addressDefinition.includes(node.httpAddr),
      'Address is in additional details',
    );
    assert.ok(
      ClientDetail.datacenterDefinition.includes(node.datacenter),
      'Datacenter is in additional details',
    );
  });

  test('/clients/:id should include resource utilization graphs', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.deepEqual(
      ClientDetail.resourceCharts.length,
      2,
      'Two resource utilization graphs',
    );
    assert.deepEqual(
      ClientDetail.resourceCharts.objectAt(0).name,
      'CPU',
      'First chart is CPU',
    );
    assert.deepEqual(
      ClientDetail.resourceCharts.objectAt(1).name,
      'Memory',
      'Second chart is Memory',
    );
  });

  test('/clients/:id should list all allocations on the node', async function (assert) {
    const allocationsCount = this.server.db.allocations.where({
      nodeId: node.id,
    }).length;

    await ClientDetail.visit({ id: node.id });

    assert.deepEqual(
      ClientDetail.allocations.length,
      allocationsCount,
      `Allocations table lists all ${allocationsCount} associated allocations`,
    );
  });

  test('/clients/:id should show empty message if there are no allocations on the node', async function (assert) {
    const emptyNode = this.server.create('node');

    await ClientDetail.visit({ id: emptyNode.id });

    assert.true(
      ClientDetail.emptyAllocations.isVisible,
      'Empty message is visible',
    );
    assert.deepEqual(ClientDetail.emptyAllocations.headline, 'No Allocations');
  });

  test('client allocations show max run deadline when configured', async function (assert) {
    const maxRunDuration = 10 * 60 * 1000000000;
    const startedAt = new Date('2025-01-02T03:04:05Z');
    const expectedDeadline = new Date(
      startedAt.getTime() + maxRunDuration / 1000000,
    );

    const batchJob = this.server.create('job', {
      type: 'batch',
      createAllocations: false,
    });
    const taskGroup = this.server.db.taskGroups.findBy({ jobId: batchJob.id });
    this.server.db.taskGroups.update(taskGroup.id, { maxRunDuration });

    const allocation = this.server.create('allocation', {
      nodeId: node.id,
      jobId: batchJob.id,
      taskGroup: taskGroup.name,
      clientStatus: 'running',
      modifyIndex: 999999,
    });

    this.server.db.taskStates
      .where({ allocationId: allocation.id })
      .forEach((taskState) => {
        this.server.db.taskStates.update(taskState.id, {
          state: 'running',
          startedAt,
        });
      });

    await ClientDetail.visit({ id: node.id });

    assert.equal(
      ClientDetail.allocationFor(allocation.id).maxRunDeadlineTooltip,
      moment(expectedDeadline).format("MMM DD, 'YY HH:mm:ss ZZ"),
      'The client allocations table shows the computed max run deadline',
    );
  });

  test('each allocation should have high-level details for the allocation', async function (assert) {
    const allocation = this.server.db.allocations
      .where({ nodeId: node.id })
      .sortBy('modifyIndex')
      .reverse()[0];

    const allocStats = this.server.db.clientAllocationStats.find(allocation.id);
    const taskGroup = this.server.db.taskGroups.findBy({
      name: allocation.taskGroup,
      jobId: allocation.jobId,
    });

    const tasks = taskGroup.taskIds.map((id) => this.server.db.tasks.find(id));
    const cpuUsed = tasks.reduce((sum, task) => sum + task.resources.CPU, 0);
    const memoryUsed = tasks.reduce(
      (sum, task) => sum + task.resources.MemoryMB,
      0,
    );

    await ClientDetail.visit({ id: node.id });

    const allocationRow = ClientDetail.allocations.objectAt(0);

    assert.deepEqual(
      allocationRow.shortId,
      allocation.id.split('-')[0],
      'Allocation short ID',
    );
    assert.deepEqual(
      allocationRow.createTime,
      moment(allocation.createTime / 1000000).format('MMM DD HH:mm:ss ZZ'),
      'Allocation create time',
    );
    assert.deepEqual(
      allocationRow.modifyTime,
      moment(allocation.modifyTime / 1000000).fromNow(),
      'Allocation modify time',
    );
    assert.deepEqual(
      allocationRow.status,
      allocation.clientStatus,
      'Client status',
    );
    assert.deepEqual(
      allocationRow.job,
      this.server.db.jobs.find(allocation.jobId).name,
      'Job name',
    );
    assert.ok(allocationRow.taskGroup, 'Task group name');
    assert.ok(allocationRow.jobVersion, 'Job Version');
    assert.deepEqual(allocationRow.volume, 'Yes', 'Volume');
    assert.strictEqual(
      Number(allocationRow.cpu),
      Math.floor(allocStats.resourceUsage.CpuStats.TotalTicks) / cpuUsed,
      'CPU %',
    );
    const roundedTicks = Math.floor(
      allocStats.resourceUsage.CpuStats.TotalTicks,
    );
    assert.deepEqual(
      allocationRow.cpuTooltip,
      `${formatHertz(roundedTicks, 'MHz')} / ${formatHertz(cpuUsed, 'MHz')}`,
      'Detailed CPU information is in a tooltip',
    );
    assert.strictEqual(
      Number(allocationRow.mem),
      allocStats.resourceUsage.MemoryStats.RSS / 1024 / 1024 / memoryUsed,
      'Memory used',
    );
    assert.deepEqual(
      allocationRow.memTooltip,
      `${formatBytes(allocStats.resourceUsage.MemoryStats.RSS)} / ${formatBytes(
        memoryUsed,
        'MiB',
      )}`,
      'Detailed memory information is in a tooltip',
    );
  });

  test('each allocation should show job information even if the job is incomplete and already in the store', async function (assert) {
    // First, visit clients to load the allocations for each visible node.
    // Don't load the job belongsTo of the allocation! Leave it unfulfilled.

    await Clients.visit();

    // Then, visit jobs to load all jobs, which should implicitly fulfill
    // the job belongsTo of each allocation pointed at each job.

    await Jobs.visit();

    // Finally, visit a node to assert that the job name and task group name are
    // present. This will require reloading the job, since task groups aren't a
    // part of the jobs list response.

    await ClientDetail.visit({ id: node.id });

    const allocationRow = ClientDetail.allocations.objectAt(0);
    const allocation = this.server.db.allocations
      .where({ nodeId: node.id })
      .sortBy('modifyIndex')
      .reverse()[0];

    assert.deepEqual(
      allocationRow.job,
      this.server.db.jobs.find(allocation.jobId).name,
      'Job name',
    );
    assert.ok(
      allocationRow.taskGroup.includes(allocation.taskGroup),
      'Task group name',
    );
  });

  test('each allocation should link to the allocation detail page', async function (assert) {
    const allocation = this.server.db.allocations
      .where({ nodeId: node.id })
      .sortBy('modifyIndex')
      .reverse()[0];

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.allocations.objectAt(0).visit();

    assert.deepEqual(
      currentURL(),
      `/allocations/${allocation.id}`,
      'Allocation rows link to allocation detail pages',
    );
  });

  test('each allocation should link to the job the allocation belongs to', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    const allocation = this.server.db.allocations.where({ nodeId: node.id })[0];
    const job = this.server.db.jobs.find(allocation.jobId);

    await ClientDetail.allocations.objectAt(0).visitJob();

    assert.deepEqual(
      currentURL(),
      `/jobs/${job.id}@default`,
      'Allocation rows link to the job detail page for the allocation',
    );
  });

  test('the allocation section should show the count of preempted allocations on the client', async function (assert) {
    const allocations = this.server.db.allocations.where({ nodeId: node.id });

    await ClientDetail.visit({ id: node.id });

    assert.strictEqual(
      Number(ClientDetail.allocationFilter.allCount),
      allocations.length,
      'All filter/badge shows all allocations count',
    );
    assert.ok(
      ClientDetail.allocationFilter.preemptionsCount.startsWith(
        allocations.filter(wasPreemptedFilter).length,
      ),
      'Preemptions filter/badge shows preempted allocations count',
    );
  });

  test('clicking the preemption badge filters the allocations table and sets a query param', async function (assert) {
    const allocations = this.server.db.allocations.where({ nodeId: node.id });

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.allocationFilter.preemptions();

    assert.deepEqual(
      ClientDetail.allocations.length,
      allocations.filter(wasPreemptedFilter).length,
      'Only preempted allocations are shown',
    );
    assert.deepEqual(
      currentURL(),
      `/clients/${node.id}?preemptions=true`,
      'Filter is persisted in the URL',
    );
  });

  test('clicking the total allocations badge resets the filter and removes the query param', async function (assert) {
    const allocations = this.server.db.allocations.where({ nodeId: node.id });

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.allocationFilter.preemptions();
    await ClientDetail.allocationFilter.all();

    assert.deepEqual(
      ClientDetail.allocations.length,
      allocations.length,
      'All allocations are shown',
    );
    assert.deepEqual(
      currentURL(),
      `/clients/${node.id}`,
      'Filter is persisted in the URL',
    );
  });

  test('navigating directly to the client detail page with the preemption query param set will filter the allocations table', async function (assert) {
    const allocations = this.server.db.allocations.where({ nodeId: node.id });

    await ClientDetail.visit({ id: node.id, preemptions: true });

    assert.deepEqual(
      ClientDetail.allocations.length,
      allocations.filter(wasPreemptedFilter).length,
      'Only preempted allocations are shown',
    );
  });

  test('/clients/:id should list all attributes for the node', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.ok(ClientDetail.attributesTable, 'Attributes table is on the page');
  });

  test('/clients/:id lists all meta attributes', async function (assert) {
    node = this.server.create('node', 'forceIPv4', 'withMeta');

    await ClientDetail.visit({ id: node.id });

    assert.ok(ClientDetail.metaTable, 'Meta attributes table is on the page');
    assert.notOk(ClientDetail.emptyMetaMessage, 'Meta attributes is not empty');

    const firstMetaKey = Object.keys(node.meta)[0];
    const firstMetaAttribute = ClientDetail.metaAttributes.objectAt(0);
    assert.deepEqual(
      firstMetaAttribute.key,
      firstMetaKey,
      'Meta attributes for the node are bound to the attributes table',
    );
    assert.deepEqual(
      firstMetaAttribute.value,
      node.meta[firstMetaKey],
      'Meta attributes for the node are bound to the attributes table',
    );
  });

  test('node metadata is uneditable by default', async function (assert) {
    window.localStorage.nomadTokenSecret = clientToken.secretId;
    node = this.server.create('node', 'forceIPv4', 'withMeta');
    await ClientDetail.visit({ id: node.id });

    assert.dom('.edit-existing-metadata-button').exists({ count: 0 });
    assert.dom('.add-dynamic-metadata').doesNotExist();
  });

  test('node metadata is editable by managers', async function (assert) {
    window.localStorage.nomadTokenSecret = managementToken.secretId;
    node = this.server.create('node', 'forceIPv4', 'withMeta');
    await ClientDetail.visit({ id: node.id });

    const numberOfExistingMetaKeys = Object.keys(node.meta).length;
    assert
      .dom('.edit-existing-metadata-button')
      .exists({ count: numberOfExistingMetaKeys });
    assert.dom('.add-dynamic-metadata').exists();
  });

  test('metadata can be added and removed', async function (assert) {
    window.localStorage.nomadTokenSecret = managementToken.secretId;
    node = this.server.create('node', 'forceIPv4', 'withMeta');
    await ClientDetail.visit({ id: node.id });

    const numberOfExistingMetaKeys = Object.keys(node.meta).length;
    assert
      .dom('.edit-existing-metadata-button')
      .exists({ count: numberOfExistingMetaKeys });
    assert.dom('.add-dynamic-metadata').exists();
    await click('.add-dynamic-metadata button');
    assert.dom('[data-test-new-metadata-button]').isDisabled();
    await fillIn('#new-meta-key', 'newKey');
    await fillIn('[data-test-metadata-editor-value]', 'newValue');
    assert.dom('[data-test-new-metadata-button]').isNotDisabled();
    await click('[data-test-new-metadata-button]');
    await waitUntil(
      () =>
        findAll('.edit-existing-metadata-button').length ===
        numberOfExistingMetaKeys + 1,
    );
    assert
      .dom('.edit-existing-metadata-button')
      .exists(
        { count: numberOfExistingMetaKeys + 1 },
        'newly added item appears',
      );

    // find the newly added one and edit it
    assert.dom('.metadata-editor').doesNotExist();
    const newMetaRow = [...findAll('[data-test-attributes-section]')].filter(
      (a) => a.textContent.includes('newKey'),
    )[0];

    await click(newMetaRow.querySelector('.edit-existing-metadata-button'));
    assert.dom('.metadata-editor').exists();
    assert.dom('.constant-key').exists('existing key shown but uneditable');
    await click('[data-test-delete-metadata]');
    await waitUntil(
      () =>
        findAll('.edit-existing-metadata-button').length ===
        numberOfExistingMetaKeys,
    );
    assert
      .dom('.edit-existing-metadata-button')
      .exists({ count: numberOfExistingMetaKeys }, 'newly added item is gone');
  });

  test('metadata can be edited', async function (assert) {
    window.localStorage.nomadTokenSecret = managementToken.secretId;
    node = this.server.create(
      'node',
      {
        meta: {
          existingKey: 'existingValue',
          'existing.nested.foo': '1',
          'existing.nested.bar': '2',
        },
      },
      'forceIPv4',
      'withMeta',
    );
    await ClientDetail.visit({ id: node.id });

    const numberOfExistingMetaKeys = Object.keys(node.meta).length;
    assert
      .dom('.edit-existing-metadata-button')
      .exists({ count: numberOfExistingMetaKeys });

    const topLevelMetaRow = [
      ...findAll('[data-test-attributes-section]'),
    ].filter((a) => a.textContent.includes('existingKey'))[0];

    await click(
      topLevelMetaRow.querySelector('.edit-existing-metadata-button'),
    );
    assert.dom('.metadata-editor').exists();
    assert.dom('.constant-key').exists('existing key shown but uneditable');
    assert.dom('[data-test-metadata-editor-value]').hasValue('existingValue');
    await fillIn('[data-test-metadata-editor-value]', 'newValue');
    await click('[data-test-update-metadata]');
    await waitUntil(() => !findAll('.metadata-editor').length);
    assert.dom('.metadata-editor').doesNotExist();
    const editedRow = [...findAll('[data-test-attributes-section]')].filter(
      (a) => a.textContent.includes('existingKey'),
    )[0];
    assert.dom(editedRow).containsText('newValue', 'value updated');

    // Cancellable by click
    await click(editedRow.querySelector('.edit-existing-metadata-button'));
    assert.dom('.metadata-editor').exists();
    await click('[data-test-cancel-metadata]');
    assert.dom('.metadata-editor').doesNotExist();

    // Cancellable by typing escape
    await click(editedRow.querySelector('.edit-existing-metadata-button'));
    assert.dom('.metadata-editor').exists();
    await triggerEvent('[data-test-metadata-editor-value]', 'keyup', {
      key: 'Escape',
    });
    assert.dom('.metadata-editor').doesNotExist();
  });

  test('/clients/:id shows an empty message when there is no meta data', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.notOk(
      ClientDetail.metaTable,
      'Meta attributes table is not on the page',
    );
    assert.ok(ClientDetail.emptyMetaMessage, 'Meta attributes is empty');
  });

  test('when the node is not found, an error message is shown, but the URL persists', async function (assert) {
    await ClientDetail.visit({ id: 'not-a-real-node' });

    assert.deepEqual(
      this.server.pretender.handledRequests
        .filter((request) => !request.url.includes('policy'))
        .findBy('status', 404).url,
      '/v1/node/not-a-real-node',
      'A request to the nonexistent node is made',
    );
    assert.deepEqual(
      currentURL(),
      '/clients/not-a-real-node',
      'The URL persists',
    );
    assert.ok(ClientDetail.error.isShown, 'Error message is shown');
    assert.deepEqual(
      ClientDetail.error.title,
      'Not Found',
      'Error message is for 404',
    );
  });

  test('/clients/:id shows the recent events list', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    assert.ok(ClientDetail.hasEvents, 'Client events section exists');
  });

  test('each node event shows basic node event information', async function (assert) {
    const event = this.server.db.nodeEvents
      .where({ nodeId: node.id })
      .sortBy('time')
      .reverse()[0];

    await ClientDetail.visit({ id: node.id });

    const eventRow = ClientDetail.events.objectAt(0);
    assert.deepEqual(
      eventRow.time,
      moment(event.time).format("MMM DD, 'YY HH:mm:ss ZZ"),
      'Event timestamp',
    );
    assert.deepEqual(eventRow.subsystem, event.subsystem, 'Event subsystem');
    assert.deepEqual(eventRow.message, event.message, 'Event message');
  });

  test('/clients/:id shows the driver status of every driver for the node', async function (assert) {
    // Set the drivers up so health and detection is well tested
    const nodeDrivers = node.drivers;
    const undetectedDriver = 'raw_exec';

    Object.values(nodeDrivers).forEach((driver) => {
      driver.Detected = true;
    });

    nodeDrivers[undetectedDriver].Detected = false;
    node.drivers = nodeDrivers;

    const drivers = Object.keys(node.drivers)
      .map((driverName) =>
        Object.assign({ Name: driverName }, node.drivers[driverName]),
      )
      .sortBy('Name');

    assert.ok(drivers.length > 0, 'Node has drivers');

    await ClientDetail.visit({ id: node.id });

    drivers.forEach((driver, index) => {
      const driverHead = ClientDetail.driverHeads.objectAt(index);

      assert.deepEqual(
        driverHead.name,
        driver.Name,
        `${driver.Name}: Name is correct`,
      );
      assert.deepEqual(
        driverHead.detected,
        driver.Detected ? 'Yes' : 'No',
        `${driver.Name}: Detection is correct`,
      );
      assert.deepEqual(
        driverHead.lastUpdated,
        moment(driver.UpdateTime).fromNow(),
        `${driver.Name}: Last updated shows time since now`,
      );

      if (driver.Name === undetectedDriver) {
        assert.notOk(
          driverHead.healthIsShown,
          `${driver.Name}: No health for the undetected driver`,
        );
      } else {
        assert.deepEqual(
          driverHead.health,
          driver.Healthy ? 'Healthy' : 'Unhealthy',
          `${driver.Name}: Health is correct`,
        );
        assert.ok(
          driverHead.healthClass.includes(
            driver.Healthy ? 'running' : 'failed',
          ),
          `${driver.Name}: Swatch with correct class is shown`,
        );
      }
    });
  });

  test('each driver can be opened to see a message and attributes', async function (assert) {
    // Only detected drivers can be expanded
    const nodeDrivers = node.drivers;
    Object.values(nodeDrivers).forEach((driver) => {
      driver.Detected = true;
    });
    node.drivers = nodeDrivers;

    const driver = Object.keys(node.drivers)
      .map((driverName) =>
        Object.assign({ Name: driverName }, node.drivers[driverName]),
      )
      .sortBy('Name')[0];

    await ClientDetail.visit({ id: node.id });
    const driverHead = ClientDetail.driverHeads.objectAt(0);
    const driverBody = ClientDetail.driverBodies.objectAt(0);

    assert.notOk(
      driverBody.descriptionIsShown,
      'Driver health description is not shown',
    );
    assert.notOk(
      driverBody.attributesAreShown,
      'Driver attributes section is not shown',
    );

    await driverHead.toggle();
    assert.deepEqual(
      driverBody.description,
      driver.HealthDescription,
      'Driver health description is now shown',
    );
    assert.ok(
      driverBody.attributesAreShown,
      'Driver attributes section is now shown',
    );
  });

  test('the status light indicates when the node is ineligible for scheduling', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'ineligible',
      status: 'ready',
    });

    await ClientDetail.visit({ id: node.id });

    assert.deepEqual(
      ClientDetail.statusLight.objectAt(0).id,
      'ineligible',
      'Title status light is in the ineligible state',
    );
  });

  test('when the node has a drain strategy with a positive deadline, the drain stategy section prints the duration', async function (assert) {
    const deadline = 5400000000000; // 1.5 hours in nanoseconds
    const forceDeadline = moment().add(1, 'd');

    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
      drainStrategy: {
        Deadline: deadline,
        ForceDeadline: forceDeadline.toISOString(),
        IgnoreSystemJobs: false,
      },
    });

    await ClientDetail.visit({ id: node.id });

    assert.ok(
      ClientDetail.drainDetails.deadline.includes(forceDeadline.fromNow(true)),
      'Deadline is shown in a human formatted way',
    );

    assert.deepEqual(
      ClientDetail.drainDetails.deadlineTooltip,
      forceDeadline.format("MMM DD, 'YY HH:mm:ss ZZ"),
      'The tooltip for deadline shows the force deadline as an absolute date',
    );

    assert.ok(
      ClientDetail.drainDetails.drainSystemJobsText.endsWith('Yes'),
      'Drain System Jobs state is shown',
    );
  });

  test('when the node has a drain stategy with no deadline, the drain stategy section mentions that and omits the force deadline', async function (assert) {
    const deadline = 0;

    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
      drainStrategy: {
        Deadline: deadline,
        ForceDeadline: '0001-01-01T00:00:00Z', // null as a date
        IgnoreSystemJobs: true,
      },
    });

    await ClientDetail.visit({ id: node.id });

    assert.notOk(
      ClientDetail.drainDetails.durationIsShown,
      'Duration is omitted',
    );

    assert.ok(
      ClientDetail.drainDetails.deadline.includes('No deadline'),
      'The value for Deadline is "no deadline"',
    );

    assert.ok(
      ClientDetail.drainDetails.drainSystemJobsText.endsWith('No'),
      'Drain System Jobs state is shown',
    );
  });

  test('when the node has a drain stategy with a negative deadline, the drain strategy section shows the force badge', async function (assert) {
    const deadline = -1;

    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
      drainStrategy: {
        Deadline: deadline,
        ForceDeadline: '0001-01-01T00:00:00Z', // null as a date
        IgnoreSystemJobs: false,
      },
    });

    await ClientDetail.visit({ id: node.id });

    assert.ok(
      ClientDetail.drainDetails.forceDrainText.endsWith('Yes'),
      'Forced Drain is described',
    );

    assert.ok(
      ClientDetail.drainDetails.duration.includes('--'),
      'Duration is shown but unset',
    );

    assert.ok(
      ClientDetail.drainDetails.deadline.includes('--'),
      'Deadline is shown but unset',
    );

    assert.ok(
      ClientDetail.drainDetails.drainSystemJobsText.endsWith('Yes'),
      'Drain System Jobs state is shown',
    );
  });

  test.skip('toggling node eligibility disables the toggle and sends the correct POST request', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    this.server.pretender.post(
      '/v1/node/:id/eligibility',
      () => [200, {}, ''],
      true,
    );

    await ClientDetail.visit({ id: node.id });
    assert.ok(ClientDetail.eligibilityToggle.isActive);

    ClientDetail.eligibilityToggle.toggle();
    await waitUntil(() => nonSearchPOSTS(this.server));

    assert.ok(ClientDetail.eligibilityToggle.isDisabled);
    this.server.pretender.resolve(
      this.server.pretender.requestReferences[0].request,
    );

    await settled();

    assert.notOk(ClientDetail.eligibilityToggle.isActive);
    assert.notOk(ClientDetail.eligibilityToggle.isDisabled);

    const request = nonSearchPOSTS(this.server)[0];
    assert.deepEqual(request.url, `/v1/node/${node.id}/eligibility`);
    assert.deepEqual(JSON.parse(request.requestBody), {
      NodeID: node.id,
      Eligibility: 'ineligible',
    });

    ClientDetail.eligibilityToggle.toggle();
    await waitUntil(() => nonSearchPOSTS(this.server).length === 2);
    this.server.pretender.resolve(
      this.server.pretender.requestReferences[0].request,
    );

    assert.ok(ClientDetail.eligibilityToggle.isActive);
    const request2 = nonSearchPOSTS(this.server)[1];

    assert.deepEqual(request2.url, `/v1/node/${node.id}/eligibility`);
    assert.deepEqual(JSON.parse(request2.requestBody), {
      NodeID: node.id,
      Eligibility: 'eligible',
    });
  });

  test('starting a drain sends the correct POST request', async function (assert) {
    let request;

    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(request.url, `/v1/node/${node.id}/drain`);
    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: 0,
          IgnoreSystemJobs: false,
        },
      },
      'Drain with default settings',
    );

    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.deadlineToggle.toggle();
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: 60 * 60 * 1000 * 1000000,
          IgnoreSystemJobs: false,
        },
      },
      'Drain with deadline toggled',
    );

    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.deadlineOptions.open();
    await ClientDetail.drainPopover.deadlineOptions.options[1].choose();
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: 4 * 60 * 60 * 1000 * 1000000,
          IgnoreSystemJobs: false,
        },
      },
      'Drain with non-default preset deadline set',
    );

    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.deadlineOptions.open();
    const optionsCount =
      ClientDetail.drainPopover.deadlineOptions.options.length;
    await ClientDetail.drainPopover.deadlineOptions.options
      .objectAt(optionsCount - 1)
      .choose();
    await ClientDetail.drainPopover.setCustomDeadline('1h40m20s');
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: ((1 * 60 + 40) * 60 + 20) * 1000 * 1000000,
          IgnoreSystemJobs: false,
        },
      },
      'Drain with custom deadline set',
    );

    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.deadlineToggle.toggle();
    await ClientDetail.drainPopover.forceDrainToggle.toggle();
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: -1,
          IgnoreSystemJobs: false,
        },
      },
      'Drain with force set',
    );

    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.systemJobsToggle.toggle();
    await ClientDetail.drainPopover.submit();

    request = nonSearchPOSTS(this.server).pop();

    assert.deepEqual(
      JSON.parse(request.requestBody),
      {
        NodeID: node.id,
        DrainSpec: {
          Deadline: -1,
          IgnoreSystemJobs: true,
        },
      },
      'Drain system jobs unset',
    );
  });

  for (const force of [false, true]) {
    test(`starting a ${force ? 'forced' : 'regular'} drain sends its message`, async function (assert) {
      const node = this.server.create('node', {
        drain: false,
        schedulingEligibility: 'eligible',
      });
      await ClientDetail.visit({ id: node.id });
      await ClientDetail.drainPopover.toggle();
      await fillIn('[data-test-drain-message]', 'Replacing a disk');

      if (force) await ClientDetail.drainPopover.forceDrainToggle.toggle();

      await ClientDetail.drainPopover.submit();
      const request = nonSearchPOSTS(this.server).pop();
      assert.strictEqual(request.url, `/v1/node/${node.id}/drain`);
      assert.deepEqual(JSON.parse(request.requestBody), {
        NodeID: node.id,
        DrainSpec: { Deadline: force ? -1 : 0, IgnoreSystemJobs: false },
        Meta: { message: 'Replacing a disk' },
      });
      const savedOptions = JSON.parse(window.localStorage.nomadDrainOptions);
      assert.false(Object.hasOwn(savedOptions, 'message'));
    });
  }

  test('canceling a drain discards the message and blank messages are omitted', async function (assert) {
    const node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });
    await ClientDetail.visit({ id: node.id });
    await ClientDetail.drainPopover.toggle();
    await fillIn('[data-test-drain-message]', 'Discard this draft');
    await ClientDetail.drainPopover.cancel();
    assert.strictEqual(nonSearchPOSTS(this.server).length, 0);

    await ClientDetail.drainPopover.toggle();
    assert.dom('[data-test-drain-message]').hasValue('');
    await fillIn('[data-test-drain-message]', '   ');
    await ClientDetail.drainPopover.submit();
    const request = nonSearchPOSTS(this.server).pop();
    assert.false(Object.hasOwn(JSON.parse(request.requestBody), 'Meta'));
  });

  test('starting a drain persists options to localstorage', async function (assert) {
    const nodes = this.server.createList('node', 2, {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    await ClientDetail.visit({ id: nodes[0].id });
    await ClientDetail.drainPopover.toggle();

    // Change all options to non-default values.
    await ClientDetail.drainPopover.deadlineToggle.toggle();
    await ClientDetail.drainPopover.deadlineOptions.open();
    const optionsCount =
      ClientDetail.drainPopover.deadlineOptions.options.length;
    await ClientDetail.drainPopover.deadlineOptions.options
      .objectAt(optionsCount - 1)
      .choose();
    await ClientDetail.drainPopover.setCustomDeadline('1h40m20s');
    await ClientDetail.drainPopover.forceDrainToggle.toggle();
    await ClientDetail.drainPopover.systemJobsToggle.toggle();

    await ClientDetail.drainPopover.submit();

    const got = JSON.parse(window.localStorage.nomadDrainOptions);
    const want = {
      deadlineEnabled: true,
      customDuration: '1h40m20s',
      selectedDurationQuickOption: { label: 'Custom', value: 'custom' },
      drainSystemJobs: false,
      forceDrain: true,
    };
    assert.deepEqual(got, want);

    // Visit another node and check that drain config is persisted.
    await ClientDetail.visit({ id: nodes[1].id });
    await ClientDetail.drainPopover.toggle();
    assert.true(ClientDetail.drainPopover.deadlineToggle.isActive);
    assert.deepEqual(ClientDetail.drainPopover.customDeadline, '1h40m20s');
    assert.true(ClientDetail.drainPopover.forceDrainToggle.isActive);
    assert.false(ClientDetail.drainPopover.systemJobsToggle.isActive);
  });

  test('the drain popover cancel button closes the popover', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    await ClientDetail.visit({ id: node.id });
    assert.notOk(ClientDetail.drainPopover.isOpen);

    await ClientDetail.drainPopover.toggle();
    assert.ok(ClientDetail.drainPopover.isOpen);

    await ClientDetail.drainPopover.cancel();
    assert.notOk(ClientDetail.drainPopover.isOpen);
    assert.strictEqual(nonSearchPOSTS(this.server).length, 0);
  });

  test('toggling eligibility is disabled while a drain is active', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
    });

    await ClientDetail.visit({ id: node.id });
    assert.ok(ClientDetail.eligibilityToggle.isDisabled);
  });

  test('stopping a drain sends the correct POST request', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
    });

    await ClientDetail.visit({ id: node.id });
    assert.ok(ClientDetail.stopDrainIsPresent);

    await ClientDetail.stopDrain.idle();
    await ClientDetail.stopDrain.confirm();

    const request = nonSearchPOSTS(this.server)[0];
    assert.deepEqual(request.url, `/v1/node/${node.id}/drain`);
    assert.deepEqual(JSON.parse(request.requestBody), {
      NodeID: node.id,
      DrainSpec: null,
    });
  });

  test('when a drain is active, the "drain" popover is labeled as the "update" popover', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
    });

    await ClientDetail.visit({ id: node.id });
    assert.deepEqual(ClientDetail.drainPopover.label, 'Update Drain');
  });

  test('forcing a drain sends the correct POST request', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
      drainStrategy: {
        Deadline: 0,
        IgnoreSystemJobs: true,
      },
    });

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.drainDetails.force.idle();
    await ClientDetail.drainDetails.force.confirm();

    const request = nonSearchPOSTS(this.server)[0];
    assert.deepEqual(request.url, `/v1/node/${node.id}/drain`);
    assert.deepEqual(JSON.parse(request.requestBody), {
      NodeID: node.id,
      DrainSpec: {
        Deadline: -1,
        IgnoreSystemJobs: true,
      },
    });
  });

  test('when stopping a drain fails, an error is shown', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
    });

    this.server.pretender.post('/v1/node/:id/drain', () => [500, {}, '']);

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.stopDrain.idle();
    await ClientDetail.stopDrain.confirm();
    await waitUntil(() => ClientDetail.stopDrainError.isPresent);

    assert.ok(ClientDetail.stopDrainError.isPresent);
    assert.ok(ClientDetail.stopDrainError.title.includes('Stop Drain Error'));

    await ClientDetail.stopDrainError.dismiss();
    assert.notOk(ClientDetail.stopDrainError.isPresent);
  });

  test('when starting a drain fails, an error message is shown', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    this.server.pretender.post('/v1/node/:id/drain', () => [500, {}, '']);

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.submit();
    await waitUntil(() => ClientDetail.drainError.isPresent);

    assert.ok(ClientDetail.drainError.isPresent);
    assert.ok(ClientDetail.drainError.title.includes('Drain Error'));

    await ClientDetail.drainError.dismiss();
    assert.notOk(ClientDetail.drainError.isPresent);
  });

  test('when updating a drain fails, an error message is shown', async function (assert) {
    node = this.server.create('node', {
      drain: true,
      schedulingEligibility: 'ineligible',
    });

    this.server.pretender.post('/v1/node/:id/drain', () => [500, {}, '']);

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.drainPopover.toggle();
    await ClientDetail.drainPopover.submit();
    await waitUntil(() => ClientDetail.drainError.isPresent);

    assert.ok(ClientDetail.drainError.isPresent);
    assert.ok(ClientDetail.drainError.title.includes('Drain Error'));

    await ClientDetail.drainError.dismiss();
    assert.notOk(ClientDetail.drainError.isPresent);
  });

  test('when toggling eligibility fails, an error message is shown', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    this.server.pretender.post('/v1/node/:id/eligibility', () => [500, {}, '']);

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.eligibilityToggle.toggle();
    await waitUntil(() => ClientDetail.eligibilityError.isPresent);

    assert.ok(ClientDetail.eligibilityError.isPresent);
    assert.ok(
      ClientDetail.eligibilityError.title.includes('Eligibility Error'),
    );

    await ClientDetail.eligibilityError.dismiss();
    assert.notOk(ClientDetail.eligibilityError.isPresent);
  });

  test('when navigating away from a client that has an error message to another client, the error is not shown', async function (assert) {
    node = this.server.create('node', {
      drain: false,
      schedulingEligibility: 'eligible',
    });

    const node2 = this.server.create('node');

    this.server.pretender.post('/v1/node/:id/eligibility', () => [500, {}, '']);

    await ClientDetail.visit({ id: node.id });
    await ClientDetail.eligibilityToggle.toggle();
    await waitUntil(() => ClientDetail.eligibilityError.isPresent);

    assert.ok(ClientDetail.eligibilityError.isPresent);
    assert.ok(
      ClientDetail.eligibilityError.title.includes('Eligibility Error'),
    );

    await ClientDetail.visit({ id: node2.id });

    assert.notOk(ClientDetail.eligibilityError.isPresent);
  });

  test('toggling eligibility and node drain are disabled when the active ACL token does not permit node write', async function (assert) {
    window.localStorage.nomadTokenSecret = clientToken.secretId;

    await ClientDetail.visit({ id: node.id });
    assert.ok(ClientDetail.eligibilityToggle.isDisabled);
    assert.ok(ClientDetail.drainPopover.isDisabled);
  });

  test('the host volumes table lists all host volumes in alphabetical order by name', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    const sortedHostVolumes = Object.keys(node.hostVolumes)
      .map((key) => node.hostVolumes[key])
      .sortBy('Name');

    assert.ok(ClientDetail.hasHostVolumes);
    assert.deepEqual(
      ClientDetail.hostVolumes.length,
      Object.keys(node.hostVolumes).length,
    );

    ClientDetail.hostVolumes.forEach((volume, index) => {
      assert.deepEqual(volume.name, sortedHostVolumes[index].Name);
    });
  });

  test('each host volume row contains information about the host volume', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    const sortedHostVolumes = Object.keys(node.hostVolumes)
      .map((key) => node.hostVolumes[key])
      .sortBy('Name');

    ClientDetail.hostVolumes[0].as((volume) => {
      const volumeRow = sortedHostVolumes[0];
      assert.deepEqual(volume.name, volumeRow.Name);
      assert.deepEqual(volume.path, volumeRow.Path);
      assert.deepEqual(
        volume.permissions,
        volumeRow.ReadOnly ? 'Read' : 'Read/Write',
      );
    });
  });

  test('the host volumes table is not shown if the client has no host volumes', async function (assert) {
    node = this.server.create('node', 'noHostVolumes');

    await ClientDetail.visit({ id: node.id });

    assert.notOk(ClientDetail.hasHostVolumes);
  });

  testFacet('Job', {
    facet: ClientDetail.facets.job,
    paramName: 'job',
    expectedOptions(allocs) {
      return Array.from(new Set(allocs.mapBy('jobId'))).sort();
    },
    async beforeEach() {
      this.server.create('node-pool');
      this.server.createList('job', 5);
      await ClientDetail.visit({ id: node.id });
    },
    filter: (alloc, selection) => selection.includes(alloc.jobId),
  });

  testFacet('Status', {
    facet: ClientDetail.facets.status,
    paramName: 'status',
    expectedOptions: [
      'Pending',
      'Running',
      'Complete',
      'Failed',
      'Lost',
      'Unknown',
    ],
    async beforeEach() {
      this.server.create('node-pool');
      this.server.createList('job', 5, { createAllocations: false });
      ['pending', 'running', 'complete', 'failed', 'lost', 'unknown'].forEach(
        (s) => {
          this.server.createList('allocation', 5, { clientStatus: s });
        },
      );

      await ClientDetail.visit({ id: node.id });
    },
    filter: (alloc, selection) => selection.includes(alloc.clientStatus),
  });

  test('fiter results with no matches display empty message', async function (assert) {
    const job = this.server.create('job', { createAllocations: false });
    this.server.create('allocation', {
      jobId: job.id,
      clientStatus: 'running',
    });

    await ClientDetail.visit({ id: node.id });
    const statusFacet = ClientDetail.facets.status;
    await statusFacet.toggle();
    await statusFacet.options.objectAt(0).toggle();

    assert.true(ClientDetail.emptyAllocations.isVisible);
    assert.deepEqual(ClientDetail.emptyAllocations.headline, 'No Matches');
  });
});

module('Acceptance | client detail (multi-namespace)', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(function () {
    this.server.create('node-pool');
    this.server.create('node', 'forceIPv4', {
      schedulingEligibility: 'eligible',
    });
    node = this.server.db.nodes[0];

    // Related models
    this.server.create('namespace');
    this.server.create('namespace', { id: 'other-namespace' });

    this.server.create('agent');

    // Make a job for each namespace, but have both scheduled on the same node
    this.server.create('job', {
      id: 'job-1',
      namespaceId: 'default',
      createAllocations: false,
    });
    this.server.createList('allocation', 3, {
      nodeId: node.id,
      jobId: 'job-1',
      clientStatus: 'running',
    });

    this.server.create('job', {
      id: 'job-2',
      namespaceId: 'other-namespace',
      createAllocations: false,
    });
    this.server.createList('allocation', 3, {
      nodeId: node.id,
      jobId: 'job-2',
      clientStatus: 'running',
    });
  });

  test('when the node has allocations on different namespaces, the associated jobs are fetched correctly', async function (assert) {
    window.localStorage.nomadActiveNamespace = 'other-namespace';

    await ClientDetail.visit({ id: node.id });

    assert.deepEqual(
      ClientDetail.allocations.length,
      this.server.db.allocations.length,
      'All allocations are scheduled on this node',
    );
    assert.ok(
      this.server.pretender.handledRequests.find(
        (r) => r.url === '/v1/job/job-1',
      ),
      'Job One fetched correctly',
    );
    assert.ok(
      this.server.pretender.handledRequests.find(
        (r) => r.url === '/v1/job/job-2?namespace=other-namespace',
      ),
      'Job Two fetched correctly',
    );
  });

  testFacet('Namespace', {
    facet: ClientDetail.facets.namespace,
    paramName: 'namespace',
    expectedOptions(allocs) {
      return Array.from(new Set(allocs.mapBy('namespace'))).sort();
    },
    async beforeEach() {
      await ClientDetail.visit({ id: node.id });
    },
    filter: (alloc, selection) => selection.includes(alloc.namespace),
  });

  test('facet Namespace | selecting namespace filters job options', async function (assert) {
    await ClientDetail.visit({ id: node.id });

    const nsFacet = ClientDetail.facets.namespace;
    const jobFacet = ClientDetail.facets.job;

    // Select both namespaces.
    await nsFacet.toggle();
    await nsFacet.options.objectAt(0).toggle();
    await nsFacet.options.objectAt(1).toggle();
    await jobFacet.toggle();

    assert.deepEqual(
      jobFacet.options.map((option) => option.label.trim()),
      ['job-1', 'job-2'],
    );

    // Select juse one namespace.
    await nsFacet.toggle();
    await nsFacet.options.objectAt(1).toggle(); // deselect second option
    await jobFacet.toggle();

    assert.deepEqual(
      jobFacet.options.map((option) => option.label.trim()),
      ['job-1'],
    );
  });
});

function testFacet(
  label,
  { facet, paramName, beforeEach, filter, expectedOptions },
) {
  test(`facet ${label} | the ${label} facet has the correct options`, async function (assert) {
    await beforeEach.call(this);
    await facet.toggle();

    let expectation;
    if (typeof expectedOptions === 'function') {
      expectation = expectedOptions.call(this, this.server.db.allocations);
    } else {
      expectation = expectedOptions;
    }

    assert.deepEqual(
      facet.options.map((option) => option.label.trim()),
      expectation,
      'Options for facet are as expected',
    );
  });

  test(`facet ${label} | the ${label} facet filters the allocations list by ${label}`, async function (assert) {
    let option;

    await beforeEach.call(this);

    await facet.toggle();
    option = facet.options.objectAt(0);
    await option.toggle();

    const selection = [option.key];
    const expectedAllocs = this.server.db.allocations
      .filter((alloc) => filter(alloc, selection))
      .sortBy('modifyIndex')
      .reverse();

    ClientDetail.allocations.forEach((alloc, index) => {
      assert.deepEqual(
        alloc.id,
        expectedAllocs[index].id,
        `Allocation at ${index} is ${expectedAllocs[index].id}`,
      );
    });
  });

  test(`facet ${label} | selecting multiple options in the ${label} facet results in a broader search`, async function (assert) {
    const selection = [];

    await beforeEach.call(this);
    await facet.toggle();

    const option1 = facet.options.objectAt(0);
    const option2 = facet.options.objectAt(1);
    await option1.toggle();
    selection.push(option1.key);
    await option2.toggle();
    selection.push(option2.key);

    const expectedAllocs = this.server.db.allocations
      .filter((alloc) => filter(alloc, selection))
      .sortBy('modifyIndex')
      .reverse();

    ClientDetail.allocations.forEach((alloc, index) => {
      assert.deepEqual(
        alloc.id,
        expectedAllocs[index].id,
        `Allocation at ${index} is ${expectedAllocs[index].id}`,
      );
    });
  });

  test(`facet ${label} | selecting options in the ${label} facet updates the ${paramName} query param`, async function (assert) {
    const selection = [];

    await beforeEach.call(this);
    await facet.toggle();

    const option1 = facet.options.objectAt(0);
    const option2 = facet.options.objectAt(1);
    await option1.toggle();
    selection.push(option1.key);
    await option2.toggle();
    selection.push(option2.key);

    assert.deepEqual(
      currentURL(),
      `/clients/${node.id}?${paramName}=${encodeURIComponent(
        JSON.stringify(selection),
      )}`,
      'URL has the correct query param key and value',
    );
  });
}
