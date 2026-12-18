/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { getPageTitle } from 'ember-page-title/test-support';
import {
  currentURL,
  settled,
  click,
  triggerKeyEvent,
  typeIn,
  visit,
  waitUntil,
} from '@ember/test-helpers';
import { module, test } from 'qunit';
import { a11yAudit } from 'ember-a11y-testing/test-support';
import { setupApplicationTest } from 'ember-qunit';
import { setupMirage } from 'ember-cli-mirage/test-support';
import pageSizeSelect from './behaviors/page-size-select';
import JobsList from 'nomad-ui/tests/pages/jobs/list';
import faker from 'nomad-ui/mirage/faker';

let managementToken, clientToken;

module('Acceptance | jobs list', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(function () {
    // Required for placing allocations (a result of creating jobs)
    this.server.create('node-pool');
    this.server.create('node');

    managementToken = this.server.create('token');
    clientToken = this.server.create('token');

    window.localStorage.clear();
    window.localStorage.nomadTokenSecret = managementToken.secretId;
  });

  test('it passes an accessibility audit', async function (assert) {
    await JobsList.visit();
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
  });

  test('visiting /jobs', async function (assert) {
    await JobsList.visit();

    assert.deepEqual(currentURL(), '/jobs');
    assert.deepEqual(getPageTitle(), 'Jobs - Nomad');
  });

  test('/jobs should list the first page of jobs sorted by modify index', async function (assert) {
    faker.seed(2);
    const jobsCount = JobsList.pageSize + 1;
    this.server.createList('job', jobsCount, { createAllocations: true });

    await JobsList.visit();

    const sortedJobs = this.server.db.jobs
      .sortBy('id')
      .sortBy('modifyIndex')
      .reverse();
    assert.deepEqual(JobsList.jobs.length, JobsList.pageSize);
    JobsList.jobs.forEach((job, index) => {
      assert.deepEqual(job.name, sortedJobs[index].name, 'Jobs are ordered');
    });
  });

  test('each job row should contain information about the job', async function (assert) {
    this.server.createList('job', 2);
    const job = this.server.db.jobs.sortBy('modifyIndex').reverse()[0];

    await JobsList.visit();

    const store = this.owner.lookup('service:store');
    const jobInStore = await store.peekRecord(
      'job',
      `["${job.id}","${job.namespace}"]`,
    );

    const jobRow = JobsList.jobs.objectAt(0);

    assert.deepEqual(jobRow.name, job.name, 'Name');
    assert.notOk(jobRow.hasNamespace);
    assert.deepEqual(jobRow.nodePool, job.nodePool, 'Node Pool');
    assert.deepEqual(jobRow.link, `/ui/jobs/${job.id}@default`, 'Detail Link');
    assert.deepEqual(
      jobRow.status,
      jobInStore.aggregateAllocStatus.label,
      'Status',
    );
    assert.deepEqual(jobRow.type, typeForJob(job), 'Type');
  });

  test('each job row should link to the corresponding job', async function (assert) {
    this.server.create('job');
    const job = this.server.db.jobs[0];

    await JobsList.visit();
    await JobsList.jobs.objectAt(0).clickName();

    assert.deepEqual(currentURL(), `/jobs/${job.id}@default`);
  });

  test('the new job button transitions to the new job page', async function (assert) {
    await JobsList.visit();
    await JobsList.runJobButton.click();

    assert.deepEqual(currentURL(), '/jobs/run');
  });

  test('the job run button is disabled when the token lacks permission', async function (assert) {
    window.localStorage.nomadTokenSecret = clientToken.secretId;

    await JobsList.visit();

    assert.ok(JobsList.runJobButton.isDisabled);
  });

  test('the anonymous policy is fetched to check whether to show the job run button', async function (assert) {
    window.localStorage.removeItem('nomadTokenSecret');

    this.server.create('policy', {
      id: 'anonymous',
      name: 'anonymous',
      rulesJSON: {
        Namespaces: [
          {
            Name: 'default',
            Capabilities: ['list-jobs', 'submit-job'],
          },
        ],
      },
    });

    await JobsList.visit();
    assert.notOk(JobsList.runJobButton.isDisabled);
  });

  test('when there are no jobs, there is an empty message', async function (assert) {
    faker.seed(1);
    await JobsList.visit();

    assert.ok(JobsList.isEmpty, 'There is an empty message');
    assert.deepEqual(
      JobsList.emptyState.headline,
      'No Jobs',
      'The message is appropriate',
    );
  });

  test('when there are jobs, but no matches for a search result, there is an empty message', async function (assert) {
    this.server.create('job', { name: 'cat 1' });
    this.server.create('job', { name: 'cat 2' });

    await JobsList.visit();

    await JobsList.search.fillIn('dog');

    assert.ok(JobsList.isEmpty, 'The empty message is shown');
    assert.deepEqual(
      JobsList.emptyState.headline,
      'No Matches',
      'The message is appropriate',
    );
  });

  test('searching resets the current page', async function (assert) {
    this.server.createList('job', JobsList.pageSize + 1, {
      createAllocations: false,
    });

    await JobsList.visit();
    await click('[data-test-pager="next"]');

    assert.ok(
      currentURL().includes('cursorAt'),
      'Page query param contains cursorAt',
    );

    await JobsList.search.fillIn('foobar');

    assert.deepEqual(
      currentURL(),
      '/jobs?filter=Name%20matches%20%22(%3Fi)foobar%22',
      'No page query param',
    );
  });

  test('when a cluster has namespaces, each job row includes the job namespace', async function (assert) {
    this.server.createList('namespace', 2);
    this.server.createList('job', 2);
    const job = this.server.db.jobs.sortBy('modifyIndex').reverse()[0];

    await JobsList.visit({ namespace: '*' });

    const jobRow = JobsList.jobs.objectAt(0);
    assert.deepEqual(jobRow.namespace, job.namespaceId);
  });

  test('when the namespace query param is set, only matching jobs are shown', async function (assert) {
    this.server.createList('namespace', 2);
    const job1 = this.server.create('job', {
      namespaceId: this.server.db.namespaces[0].id,
    });
    const job2 = this.server.create('job', {
      namespaceId: this.server.db.namespaces[1].id,
    });

    await JobsList.visit();
    assert.deepEqual(JobsList.jobs.length, 2, 'All jobs by default');

    const firstNamespace = this.server.db.namespaces[0];
    await JobsList.visit({ filter: `Namespace == ${firstNamespace.id}` });
    assert.deepEqual(
      JobsList.jobs.length,
      1,
      'One job in the default namespace',
    );
    assert.deepEqual(
      JobsList.jobs.objectAt(0).name,
      job1.name,
      'The correct job is shown',
    );

    const secondNamespace = this.server.db.namespaces[1];
    await JobsList.visit({ filter: `Namespace == ${secondNamespace.id}` });

    assert.deepEqual(
      JobsList.jobs.length,
      1,
      `One job in the ${secondNamespace.name} namespace`,
    );
    assert.deepEqual(
      JobsList.jobs.objectAt(0).name,
      job2.name,
      'The correct job is shown',
    );
  });

  test('when accessing jobs is forbidden, show a message with a link to the tokens page', async function (assert) {
    this.server.pretender.get('/v1/jobs/statuses', () => [403, {}, null]);

    await JobsList.visit();
    assert.deepEqual(JobsList.error.title, 'Not Authorized');

    await JobsList.error.seekHelp();
    assert.deepEqual(currentURL(), '/settings/tokens');
  });

  test('when a gateway timeout error occurs, appropriate options are shown', async function (assert) {
    // Initial request is fine
    await JobsList.visit();

    assert.dom('#jobs-list-cache-warning').doesNotExist();

    this.server.pretender.get('/v1/jobs/statuses', () => [
      504,
      {
        errors: [
          {
            status: '504',
          },
        ],
      },
      null,
    ]);
    const controller = this.owner.lookup('controller:jobs.index');
    let currentParams = {
      per_page: 10,
    };

    await controller.watchJobIDs.perform(currentParams, 0);
    // Manually set its "isRunning" attribute for testing purposes
    // (existence of one of the buttons depends on blocking query running, which Ember testing doesnt really support)
    controller.watchJobIDs.isRunning = true;
    await settled();

    assert.dom('#jobs-list-cache-warning').exists();

    assert
      .dom('.flash-message.alert-critical')
      .exists('A toast error message pops up.');

    await click('[data-test-pause-fetching]');
    assert
      .dom('.flash-message.alert-critical')
      .doesNotExist('Error message removed when fetrching is paused');
    assert.dom('#jobs-list-cache-warning').exists('Cache warning remains');

    this.server.pretender.get('/v1/jobs/statuses', () => [200, {}, null]);
    await click('[data-test-restart-fetching]');
    assert
      .dom('#jobs-list-cache-warning')
      .doesNotExist('Cache warning removed when fetching is restarted');
  });

  // Superseded blocking queries are often aborted after their 200 headers
  // arrive, so the abort lands on the body read. ember-data then tries to
  // JSON.parse the rejection and hands back a SyntaxError, not an AbortError.
  // Stub only the next /v1/jobs/statuses request for the given method, then
  // restore the real fetch so follow-up queries are served by mirage.
  // `failBody` fails the body read on its own, without any abort. Resolves
  // `readingBody` once ember-data starts reading the 200 response body, so a
  // test can abort mid-read exactly as a superseded blocking query does.
  function stubStatusesBodyRead(adapter, method, { failBody = false } = {}) {
    let markReadingBody;
    const readingBody = new Promise((resolve) => (markReadingBody = resolve));
    const fetchRequest = adapter._fetchRequest;
    adapter._fetchRequest = function (options) {
      if (
        !options.url.includes('/v1/jobs/statuses') ||
        options.method !== method
      ) {
        return fetchRequest.call(this, options);
      }
      adapter._fetchRequest = fetchRequest;
      const { signal } = options;
      const aborted = () =>
        new DOMException('The user aborted a request.', 'AbortError');
      return Promise.resolve({
        ok: true,
        status: 200,
        statusText: 'OK',
        headers: new Headers(),
        text: () =>
          new Promise((resolve, reject) => {
            markReadingBody();
            if (failBody) {
              reject(new TypeError('network error'));
            } else if (signal.aborted) {
              // Matches real fetch: reading the body after an abort rejects.
              reject(aborted());
            } else {
              signal.addEventListener('abort', () => reject(aborted()));
            }
          }),
      });
    };
    return readingBody;
  }

  test('aborting an in-flight job IDs query does not show an error toast', async function (assert) {
    this.server.createList('job', 3, { createAllocations: false });
    await JobsList.visit();

    const controller = this.owner.lookup('controller:jobs.index');
    const readingBody = stubStatusesBodyRead(
      this.owner.lookup('service:store').adapterFor('job'),
      'GET',
    );

    const query = controller.jobQuery({ per_page: 10 });
    await readingBody;
    controller.watchList.jobsIndexIDsController.abort();
    await query;
    await settled();

    assert
      .dom('.flash-message.alert-critical')
      .doesNotExist('A superseded job IDs query is not reported as an error');
  });

  test('aborting an in-flight job details query does not show an error toast', async function (assert) {
    this.server.createList('job', 3, { createAllocations: false });
    await JobsList.visit();

    const controller = this.owner.lookup('controller:jobs.index');
    const readingBody = stubStatusesBodyRead(
      this.owner.lookup('service:store').adapterFor('job'),
      'POST',
    );

    const query = controller.jobAllocsQuery({ jobs: controller.jobIDs });
    await readingBody;
    controller.watchList.jobsIndexDetailsController.abort();
    await query;
    await settled();

    assert
      .dom('.flash-message.alert-critical')
      .doesNotExist(
        'A superseded job details query is not reported as an error',
      );
  });

  test('a failed body read that was not aborted still shows an error toast', async function (assert) {
    this.server.createList('job', 3, { createAllocations: false });
    await JobsList.visit();

    const controller = this.owner.lookup('controller:jobs.index');
    const readingBody = stubStatusesBodyRead(
      this.owner.lookup('service:store').adapterFor('job'),
      'GET',
      { failBody: true },
    );

    await controller.jobQuery({ per_page: 10 });
    await readingBody;
    await settled();

    assert
      .dom('.flash-message.alert-critical')
      .exists('A genuine fetch failure is still reported');
  });

  function typeForJob(job) {
    return job.periodic
      ? 'periodic'
      : job.parameterized
        ? 'parameterized'
        : job.type;
  }

  test('the jobs list page has appropriate faceted search options', async function (assert) {
    await JobsList.visit();

    assert.ok(
      JobsList.facets.namespace.isHidden,
      'Namespace facet not found (no namespaces)',
    );
    assert.ok(JobsList.facets.type.isPresent, 'Type facet found');
    assert.ok(JobsList.facets.status.isPresent, 'Status facet found');
    assert.ok(JobsList.facets.nodePool.isPresent, 'Node Pools facet found');
    assert.notOk(
      JobsList.facets.namespace.isPresent,
      'Namespace facet not found by default',
    );
  });

  testFacet('Namespace', {
    facet: JobsList.facets.namespace,
    paramName: 'namespace',
    expectedOptions: ['default', 'namespace-2'],
    dynamicStrings: true,
    async beforeEach() {
      this.server.create('namespace', { id: 'default' });
      this.server.create('namespace', { id: 'namespace-2' });
      this.server.createList('job', 2, { namespaceId: 'default' });
      this.server.createList('job', 2, { namespaceId: 'namespace-2' });
      await JobsList.visit();
    },
    filter(job, selection) {
      return selection.includes(job.namespaceId);
    },
  });

  testFacet('Type', {
    facet: JobsList.facets.type,
    paramName: 'type',
    expectedOptions: ['batch', 'service', 'system', 'sysbatch'],
    async beforeEach() {
      this.server.createList('job', 2, {
        createAllocations: false,
        type: 'batch',
      });
      this.server.createList('job', 2, {
        createAllocations: false,
        type: 'batch',
        periodic: true,
        childrenCount: 0,
      });
      this.server.createList('job', 2, {
        createAllocations: false,
        type: 'batch',
        parameterized: true,
        childrenCount: 0,
      });
      this.server.createList('job', 2, {
        createAllocations: false,
        type: 'service',
      });
      await JobsList.visit();
    },
    filter(job, selection) {
      let displayType = job.type;
      return selection.includes(displayType);
    },
  });

  testFacet('Status', {
    facet: JobsList.facets.status,
    paramName: 'status',
    expectedOptions: ['pending', 'running', 'dead'],
    async beforeEach() {
      this.server.createList('job', 2, {
        status: 'pending',
        createAllocations: false,
        childrenCount: 0,
      });
      this.server.createList('job', 2, {
        status: 'running',
        createAllocations: false,
        childrenCount: 0,
      });
      this.server.createList('job', 2, {
        status: 'dead',
        createAllocations: false,
        childrenCount: 0,
      });
      await JobsList.visit();
    },
    filter: (job, selection) => selection.includes(job.status),
  });

  test('when the facet selections result in no matches, the empty state states why', async function (assert) {
    this.server.createList('job', 2, {
      status: 'pending',
      createAllocations: false,
      childrenCount: 0,
    });

    await JobsList.visit();

    await JobsList.facets.status.toggle();
    await JobsList.facets.status.options.objectAt(1).toggle();
    assert.ok(JobsList.isEmpty, 'There is an empty message');
    assert.deepEqual(
      JobsList.emptyState.headline,
      'No Matches',
      'The message is appropriate',
    );
  });

  test('the jobs list is immediately filtered based on query params', async function (assert) {
    this.server.create('job', { type: 'batch', createAllocations: false });
    this.server.create('job', { type: 'service', createAllocations: false });

    await JobsList.visit({ filter: 'Type == batch' });

    assert.deepEqual(
      JobsList.jobs.length,
      1,
      'Only one job shown due to query param',
    );
  });

  test('when the user has a client token that has a namespace with a policy to run a job', async function (assert) {
    const READ_AND_WRITE_NAMESPACE = 'read-and-write-namespace';
    const READ_ONLY_NAMESPACE = 'read-only-namespace';

    this.server.create('namespace', { id: READ_AND_WRITE_NAMESPACE });
    this.server.create('namespace', { id: READ_ONLY_NAMESPACE });

    const policy = this.server.create('policy', {
      id: 'something',
      name: 'something',
      rulesJSON: {
        Namespaces: [
          {
            Name: READ_AND_WRITE_NAMESPACE,
            Capabilities: ['submit-job'],
          },
          {
            Name: READ_ONLY_NAMESPACE,
            Capabilities: ['list-job'],
          },
        ],
      },
    });

    clientToken.policyIds = [policy.id];
    clientToken.save();

    window.localStorage.nomadTokenSecret = clientToken.secretId;

    await JobsList.visit({ namespace: READ_AND_WRITE_NAMESPACE });
    assert.notOk(JobsList.runJobButton.isDisabled);

    await JobsList.visit({ namespace: READ_ONLY_NAMESPACE });
    assert.notOk(JobsList.runJobButton.isDisabled);
  });

  test('when the user has no client tokens that allow them to run a job', async function (assert) {
    const READ_AND_WRITE_NAMESPACE = 'read-and-write-namespace';
    const READ_ONLY_NAMESPACE = 'read-only-namespace';

    this.server.create('namespace', { id: READ_ONLY_NAMESPACE });

    const policy = this.server.create('policy', {
      id: 'something',
      name: 'something',
      rulesJSON: {
        Namespaces: [
          {
            Name: READ_ONLY_NAMESPACE,
            Capabilities: ['list-job'],
          },
        ],
      },
    });

    clientToken.policyIds = [policy.id];
    clientToken.save();

    window.localStorage.nomadTokenSecret = clientToken.secretId;

    await JobsList.visit({ namespace: READ_AND_WRITE_NAMESPACE });
    assert.ok(JobsList.runJobButton.isDisabled);

    await JobsList.visit({ namespace: READ_ONLY_NAMESPACE });
    assert.ok(JobsList.runJobButton.isDisabled);
  });

  pageSizeSelect({
    resourceName: 'job',
    pageObject: JobsList,
    pageObjectList: JobsList.jobs,
    async setup() {
      this.server.createList('job', JobsList.pageSize, {
        shallow: true,
        createAllocations: false,
      });
      await JobsList.visit();
    },
  });

  test('the run job button works when filters are set', async function (assert) {
    this.server.create('job', {
      name: 'un',
      createAllocations: false,
      childrenCount: 0,
      type: 'batch',
    });

    this.server.create('job', {
      name: 'deux',
      createAllocations: false,
      childrenCount: 0,
      type: 'system',
    });

    await JobsList.visit();

    await JobsList.facets.type.toggle();
    await JobsList.facets.type.options[0].toggle();

    await JobsList.runJobButton.click();
    assert.deepEqual(currentURL(), '/jobs/run');
  });

  test('Parent/child jobs are displayed correctly', async function (assert) {
    localStorage.setItem('nomadPageSize', '10');
    createJobs(this.server, 5);

    let periodicJob = this.server.create('job', 'periodic', {
      name: 'periodic',
      id: 'periodic',
      childrenCount: 10,
    });

    // Set all children of that job to have a status of "running"
    this.server.db.jobs.where({ parentId: periodicJob.id }).forEach((job) => {
      this.server.db.jobs.update(job.id, { status: 'running' });
    });

    await JobsList.visit();

    assert.dom('[data-test-job-row="periodic"]').exists();
    assert
      .dom('.job-row')
      .exists(
        { count: 6 },
        'Even though a periodic job has 10 children, only the parent is shown',
      );

    assert.dom('.allocation-status-row').exists({ count: 5 });
    assert
      .dom('[data-test-job-row="periodic"] .allocation-status-row')
      .doesNotExist('Parent job doesnt have an allocs chart');

    assert
      .dom('[data-test-job-row="periodic"] [data-test-job-status]')
      .hasText('10 running jobs', 'Parent job status indicates running jobs');

    this.server.db.jobs.where({ parentId: periodicJob.id }).forEach((job) => {
      this.server.db.jobs.update(job.id, { status: 'dead' });
    });

    const controller = this.owner.lookup('controller:jobs.index');
    let currentParams = {
      per_page: 10,
    };

    // We have to wait for watchJobIDs to trigger the "dueling query" with watchJobs.
    // Since we can't await the watchJobs promise directly, poll for the parent
    // status text to update before making assertions.
    await controller.watchJobIDs.perform(currentParams, 0);

    await waitUntil(
      () =>
        document
          .querySelector(
            '[data-test-job-row="periodic"] [data-test-job-status]',
          )
          ?.textContent?.trim() === '10 completed jobs',
      {
        timeout: 5000,
      },
    );

    assert
      .dom('[data-test-job-row="periodic"] [data-test-job-status]')
      .hasText(
        '10 completed jobs',
        'Parent job status indicates complete jobs',
      );

    await click('[data-test-job-row="periodic"]');
    assert
      .dom('[data-test-child-job-row]')
      .exists({ count: 10 }, 'All children are shown');

    localStorage.removeItem('nomadPageSize');
  });

  test('aggregateAllocStatus reflects job status correctly', async function (assert) {
    const defaultJobParams = {
      createAllocations: true,
      shallow: true,
      resourceSpec: Array(1).fill('M: 257, C: 500'),
      groupAllocCount: 10,
      noActiveDeployment: true,
      noFailedPlacements: true,
      status: 'running',
      type: 'service',
    };

    this.server.create('job', {
      ...defaultJobParams,
      id: 'healthy-job',
      allocStatusDistribution: {
        running: 1,
      },
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'degraded-job',
      allocStatusDistribution: {
        running: 0.9,
        failed: 0.1,
      },
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'recovering-job',
      allocStatusDistribution: {
        running: 0.9,
        pending: 0.1,
      },
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'completed-job',
      allocStatusDistribution: {
        complete: 1,
      },
      type: 'batch',
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'running-job',
      allocStatusDistribution: {
        running: 1,
      },
      type: 'batch',
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'queued-batch-job',
      type: 'batch',
      status: 'pending',
      createAllocations: false,
      groupAllocCount: 10,
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'pending-sysbatch-job',
      type: 'sysbatch',
      status: 'pending',
      createAllocations: false,
      groupAllocCount: 10,
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'failed-job',
      allocStatusDistribution: {
        failed: 1,
      },
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'failed-garbage-collected-job',
      type: 'service',
      allocStatusDistribution: {
        unknown: 1,
      },
      status: 'running',
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'stopped-job',
      type: 'service',
      allocStatusDistribution: {
        unknown: 1,
      },
      status: 'dead',
      stopped: true,
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'deploying-job',
      allocStatusDistribution: {
        running: 0.5,
        pending: 0.5,
      },
      noActiveDeployment: false,
      activeDeployment: true,
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'scaled-down-job',
      groupAllocCount: 0,
      status: 'dead',
    });

    this.server.create('job', {
      ...defaultJobParams,
      id: 'ancient-system-job',
      status: 'dead',
      type: 'system',
      groupAllocCount: 0,
    });

    await JobsList.visit();

    assert
      .dom('[data-test-job-row="healthy-job"] [data-test-job-status]')
      .hasText('Healthy', 'Healthy job is healthy');
    // and all the rest
    assert
      .dom('[data-test-job-row="degraded-job"] [data-test-job-status]')
      .hasText('Degraded', 'Degraded job is degraded');
    assert
      .dom('[data-test-job-row="recovering-job"] [data-test-job-status]')
      .hasText('Recovering', 'Recovering job is recovering');
    assert
      .dom('[data-test-job-row="completed-job"] [data-test-job-status]')
      .hasText('Complete', 'Completed job is completed');
    assert
      .dom('[data-test-job-row="running-job"] [data-test-job-status]')
      .hasText('Running', 'Running job is running');
    assert
      .dom('[data-test-job-row="queued-batch-job"] [data-test-job-status]')
      .hasText('Pending', 'Queued batch job is pending');
    assert
      .dom('[data-test-job-row="pending-sysbatch-job"] [data-test-job-status]')
      .doesNotIncludeText(
        'Pending',
        'Pending sysbatch job should not use the queued-batch pending label',
      );
    assert
      .dom('[data-test-job-row="failed-job"] [data-test-job-status]')
      .hasText('Failed', 'Failed job is failed');
    assert
      .dom(
        '[data-test-job-row="failed-garbage-collected-job"] [data-test-job-status]',
      )
      .hasText('Failed', 'Failed garbage collected job is failed');
    assert
      .dom('[data-test-job-row="stopped-job"] [data-test-job-status]')
      .hasText('Stopped', 'Stopped job is stopped');
    assert
      .dom('[data-test-job-row="deploying-job"] [data-test-job-status]')
      .hasText('Deploying', 'Deploying job is deploying');
    assert
      .dom('[data-test-job-row="scaled-down-job"] [data-test-job-status]')
      .hasText('Scaled Down', 'Scaled down job is scaled down');
    assert
      .dom('[data-test-job-row="ancient-system-job"] [data-test-job-status]')
      .hasText('Scaled Down', 'System job with no allocs is scaled down');
  });

  test('Jobs with schedule blocks indicate when a task is paused', async function (assert) {
    this.server.create('job', {
      name: 'regular-job-1',
      createAllocations: true,
    });
    this.server.create('job', {
      name: 'regular-job-2',
      createAllocations: true,
    });
    this.server.create('job', {
      name: 'time-based-job',
      id: 'time-based-job',
      createAllocations: true,
      type: 'service',
      withPausedTasks: true,
      shallow: false,
      resourceSpec: Array(1).fill('M: 257, C: 500'),
      groupAllocCount: 1,
      groupTaskCount: 1,
      allocStatusDistribution: {
        pending: 1,
      },
      noActiveDeployment: true,
      status: 'pending',
      clientStatus: 'pending',
      noFailedPlacements: true,
    });

    const allocID = this.server.db.allocations.findBy({
      jobId: 'time-based-job',
    }).id;
    const groupID = this.server.db.taskGroups.findBy({
      jobId: 'time-based-job',
    }).id;
    const task = this.server.db.tasks.findBy({ taskGroupID: groupID });

    await JobsList.visit();

    assert.dom('[data-test-job-row="time-based-job"]').exists();
    assert
      .dom('[data-test-paused-task-indicator]')
      .exists({ count: 1 }, 'Paused task indicator is shown');
    await click('[data-test-job-row="time-based-job"]');
    await click(`[data-test-allocation="${allocID}"]`);
    await click(`[data-test-task-row="${task.name}"]`);
    assert.dom('.time-based-alert').exists();
  });

  module('Pagination', function () {
    module('Buttons are appropriately disabled', function () {
      test('when there are no jobs', async function (assert) {
        await JobsList.visit();
        assert.dom('[data-test-pager="first"]').doesNotExist();
        assert.dom('[data-test-pager="previous"]').doesNotExist();
        assert.dom('[data-test-pager="next"]').doesNotExist();
        assert.dom('[data-test-pager="last"]').doesNotExist();
      });
      test('when there are fewer jobs than your page size setting', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 5);
        await JobsList.visit();
        assert.dom('[data-test-pager="first"]').isDisabled();
        assert.dom('[data-test-pager="previous"]').isDisabled();
        assert.dom('[data-test-pager="next"]').isDisabled();
        assert.dom('[data-test-pager="last"]').isDisabled();
        localStorage.removeItem('nomadPageSize');
      });
      test('when you have plenty of jobs', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 25);
        await JobsList.visit();
        assert.dom('.job-row').exists({ count: 10 });
        assert.dom('[data-test-pager="first"]').isDisabled();
        assert.dom('[data-test-pager="previous"]').isDisabled();
        assert.dom('[data-test-pager="next"]').isNotDisabled();
        assert.dom('[data-test-pager="last"]').isNotDisabled();
        // Clicking next brings me to another full page
        await click('[data-test-pager="next"]');
        assert.dom('.job-row').exists({ count: 10 });
        assert.dom('[data-test-pager="first"]').isNotDisabled();
        assert.dom('[data-test-pager="previous"]').isNotDisabled();
        assert.dom('[data-test-pager="next"]').isNotDisabled();
        assert.dom('[data-test-pager="last"]').isNotDisabled();
        // clicking next again brings me to the last page, showing jobs 20-25
        await click('[data-test-pager="next"]');
        assert.dom('.job-row').exists({ count: 5 });
        assert.dom('[data-test-pager="first"]').isNotDisabled();
        assert.dom('[data-test-pager="previous"]').isNotDisabled();
        assert.dom('[data-test-pager="next"]').isDisabled();
        assert.dom('[data-test-pager="last"]').isDisabled();
        localStorage.removeItem('nomadPageSize');
      });
      test('paging back onto the first page disables first and previous', async function (assert) {
        // Paging prev lands on a server-minted cursor rather than an empty one,
        // so the first page reached by paging back must still recognize it is
        // the first page and disable first/previous, not leave them enabled for
        // a dead click that just re-renders the same page.
        const pageSize = 5;
        const total = 15; // three pages: [15..11], [10..6], [5..1]
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();
        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        await click('[data-test-pager="next"]');
        await click('[data-test-pager="previous"]');

        assert.deepEqual(
          modifyIndexes(),
          [15, 14, 13, 12, 11],
          'previous returns to the first page',
        );
        assert
          .dom('[data-test-pager="previous"]')
          .isDisabled('previous is disabled back on the first page');
        assert
          .dom('[data-test-pager="first"]')
          .isDisabled('first is disabled back on the first page');

        localStorage.removeItem('nomadPageSize');
      });
    });
    module('Jobs are appropriately sorted by modify index', function () {
      test('on a single long page', async function (assert) {
        const jobsToCreate = 25;
        localStorage.setItem('nomadPageSize', '25');
        createJobs(this.server, jobsToCreate);
        await JobsList.visit();
        assert.dom('.job-row').exists({ count: 25 });
        // Check the data-test-modify-index attribute on each row
        let rows = document.querySelectorAll('.job-row');
        let modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse(),
          'Jobs are sorted by modify index',
        );
        localStorage.removeItem('nomadPageSize');
      });
      test('across multiple pages', async function (assert) {
        const jobsToCreate = 90;
        const pageSize = 25;
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, jobsToCreate);
        await JobsList.visit();
        let rows = document.querySelectorAll('.job-row');
        let modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(0, pageSize),
          'First page is sorted by modify index',
        );
        // Click next
        await click('[data-test-pager="next"]');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(pageSize, pageSize * 2),
          'Second page is sorted by modify index',
        );

        // Click next again
        await click('[data-test-pager="next"]');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(pageSize * 2, pageSize * 3),
          'Third page is sorted by modify index',
        );

        // Click previous
        await click('[data-test-pager="previous"]');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(pageSize, pageSize * 2),
          'Second page is sorted by modify index',
        );

        // Click next twice, should be the last page, and therefore fewer than pageSize jobs
        await click('[data-test-pager="next"]');
        await click('[data-test-pager="next"]');

        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(pageSize * 3),
          'Fourth page is sorted by modify index',
        );
        assert.deepEqual(
          rows.length,
          jobsToCreate - pageSize * 3,
          'Last page has fewer jobs',
        );

        // Go back to the first page
        await click('[data-test-pager="first"]');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(0, pageSize),
          'First page is sorted by modify index',
        );

        // Click "last" to get an even number of jobs at the end of the list
        await click('[data-test-pager="last"]');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(-pageSize),
          'Last page is sorted by modify index',
        );
        assert.deepEqual(
          rows.length,
          pageSize,
          'Last page has the correct number of jobs',
        );

        // type "{{" to go to the beginning
        triggerKeyEvent('.page-layout', 'keydown', '{');
        await triggerKeyEvent('.page-layout', 'keydown', '{');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(0, pageSize),
          'Keynav takes me back to the starting page',
        );

        // type "]]" to go forward a page
        triggerKeyEvent('.page-layout', 'keydown', ']');
        await triggerKeyEvent('.page-layout', 'keydown', ']');
        rows = document.querySelectorAll('.job-row');
        modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(jobsToCreate)
            .fill()
            .map((_, i) => i + 1)
            .reverse()
            .slice(pageSize, pageSize * 2),
          'Keynav takes me forward a page',
        );

        localStorage.removeItem('nomadPageSize');
      });
      test('jobs that share a modify index paginate without duplicates or gaps', async function (assert) {
        // Regression test for the ModifyIndex-only pagination cursor: several
        // jobs can share a ModifyIndex, and the cursor must still reach each of
        // them exactly once instead of repeating a page or stranding jobs.
        const pageSize = 5;
        const total = 12; // more than two pages, all sharing one modify index
        localStorage.setItem('nomadPageSize', pageSize.toString());
        for (let i = 0; i < total; i++) {
          const id = `shared-${String(i).padStart(2, '0')}`;
          this.server.create('job', {
            id,
            name: id,
            namespaceId: 'default',
            modifyIndex: 1000, // identical across all of them
            createAllocations: false,
            shallow: true,
          });
        }

        await JobsList.visit();

        // Walk forward to the end, collecting every job we see on each page.
        const seen = [];
        for (let guard = 0; guard <= total; guard++) {
          for (let i = 0; i < JobsList.jobs.length; i++) {
            seen.push(JobsList.jobs.objectAt(i).name);
          }
          const next = document.querySelector('[data-test-pager="next"]');
          if (!next || next.disabled) {
            break;
          }
          await click('[data-test-pager="next"]');
        }

        const unique = new Set(seen);
        assert.strictEqual(
          seen.length,
          unique.size,
          'no job was shown on more than one page',
        );
        assert.strictEqual(
          unique.size,
          total,
          'every job sharing the modify index was reachable',
        );
        localStorage.removeItem('nomadPageSize');
      });

      test('cursorAt is a string or undefined, never null, while paging', async function (assert) {
        // cursorAt must always be a string or undefined, never null: undefined
        // is omitted from the query string, null is not.
        const pageSize = 5;
        const total = 12; // three pages: 5, 5, 2
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();

        const controller = this.owner.lookup('controller:jobs.index');

        assert.strictEqual(
          controller.cursorAt,
          undefined,
          'cursorAt is undefined on the first page',
        );

        await click('[data-test-pager="next"]');
        assert.strictEqual(
          typeof controller.cursorAt,
          'string',
          'cursorAt is a string after paging forward',
        );

        // Paging back onto the first page drops the cursor, so the first page
        // re-reads from the top and picks up jobs created since.
        await click('[data-test-pager="previous"]');
        assert.strictEqual(
          controller.cursorAt,
          undefined,
          'cursorAt is undefined back on the first page',
        );
        assert.notOk(
          currentURL().includes('cursorAt'),
          'URL has no cursorAt back on the first page',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('Previous from the last page navigates to the penultimate page', async function (assert) {
        // Jumping to the last page and clicking Previous should land on the
        // penultimate page, not on a previously-visited page.
        const pageSize = 5;
        const total = 15; // three full pages: [15..11], [10..6], [5..1]
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();
        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        await click('[data-test-pager="last"]');
        assert.deepEqual(
          modifyIndexes(),
          [5, 4, 3, 2, 1],
          'last page shows the oldest jobs',
        );

        await click('[data-test-pager="previous"]');
        assert.deepEqual(
          modifyIndexes(),
          [10, 9, 8, 7, 6],
          'previous goes to the penultimate page, not back to the first',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('paging backward from the last page reaches every page without duplicates or gaps', async function (assert) {
        // Starting from the last page and clicking Previous repeatedly should
        // visit every job exactly once and stop at the first page.
        const pageSize = 5;
        const total = 15;
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();
        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        await click('[data-test-pager="last"]');

        const seen = [];
        for (let guard = 0; guard <= total; guard++) {
          seen.push(...modifyIndexes());
          const prev = document.querySelector('[data-test-pager="previous"]');
          if (!prev || prev.disabled) {
            break;
          }
          await click('[data-test-pager="previous"]');
        }

        const unique = new Set(seen);
        assert.strictEqual(
          seen.length,
          unique.size,
          'no job was shown on more than one page while paging backward',
        );
        assert.strictEqual(
          unique.size,
          total,
          'every job was reachable paging backward from the last page',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('paging backward through jobs that share a modify index has no duplicates or gaps', async function (assert) {
        // Backward counterpart to the forward shared-modify-index test: when
        // jobs share a modify index the previous-page cursor must respect the
        // namespace/id tiebreak, or paging back repeats or strands jobs.
        const pageSize = 5;
        const total = 15;
        localStorage.setItem('nomadPageSize', pageSize.toString());
        for (let i = 0; i < total; i++) {
          const id = `shared-${String(i).padStart(2, '0')}`;
          this.server.create('job', {
            id,
            name: id,
            namespaceId: 'default',
            modifyIndex: 1000, // identical across all of them
            createAllocations: false,
            shallow: true,
          });
        }

        await JobsList.visit();
        await click('[data-test-pager="last"]');

        const seen = [];
        for (let guard = 0; guard <= total; guard++) {
          for (let i = 0; i < JobsList.jobs.length; i++) {
            seen.push(JobsList.jobs.objectAt(i).name);
          }
          const prev = document.querySelector('[data-test-pager="previous"]');
          if (!prev || prev.disabled) {
            break;
          }
          await click('[data-test-pager="previous"]');
        }

        const unique = new Set(seen);
        assert.strictEqual(
          seen.length,
          unique.size,
          'no job was shown on more than one page while paging backward',
        );
        assert.strictEqual(
          unique.size,
          total,
          'every job sharing the modify index was reachable paging backward',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('next, previous, first, and last all page with server-minted cursors', async function (assert) {
        // The UI pages using only tokens the server minted, never one it builds
        // itself. "last" reverse-walks for one fewer than a page so the server's
        // nextToken lands on the final page's start, so even that jump reuses a
        // minted token. Staying token-agnostic is what lets the list page against
        // an older backend (e.g. mid rolling-upgrade) that mints a legacy token
        // format the UI would otherwise have to know how to build.
        const pageSize = 5;
        const total = 15; // three aligned pages: [15..11], [10..6], [5..1]
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();

        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        await click('[data-test-pager="next"]');
        assert.deepEqual(
          modifyIndexes(),
          [10, 9, 8, 7, 6],
          'next advances a page',
        );

        await click('[data-test-pager="next"]');
        assert.deepEqual(
          modifyIndexes(),
          [5, 4, 3, 2, 1],
          'next reaches the last page',
        );

        await click('[data-test-pager="previous"]');
        assert.deepEqual(
          modifyIndexes(),
          [10, 9, 8, 7, 6],
          'previous returns to the middle page',
        );

        await click('[data-test-pager="first"]');
        assert.deepEqual(
          modifyIndexes(),
          [15, 14, 13, 12, 11],
          'first returns to the first page',
        );

        await click('[data-test-pager="last"]');
        assert.deepEqual(
          modifyIndexes(),
          [5, 4, 3, 2, 1],
          'last jumps to the final page',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('changing the page size resets to the first page', async function (assert) {
        // Page boundaries depend on page size, so the current cursor is stale
        // once it changes; the controller must reset to the first page instead
        // of paging from a cursor that no longer lines up.
        const pageSize = 5;
        const total = 15;
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        await JobsList.visit();
        const controller = this.owner.lookup('controller:jobs.index');
        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        await click('[data-test-pager="next"]');
        assert.strictEqual(
          typeof controller.cursorAt,
          'string',
          'on a later page the cursor is set',
        );

        controller.handlePageSizeChange(10);
        await settled();

        assert.strictEqual(
          controller.cursorAt,
          undefined,
          'changing page size drops the cursor',
        );
        assert.deepEqual(
          modifyIndexes(),
          [15, 14, 13, 12, 11, 10, 9, 8, 7, 6],
          'the first page is shown at the new page size',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('cold-loading a shared or refreshed URL past the first page renders it and pages correctly', async function (assert) {
        // A deep-linked/shared URL or a refresh lands on a page with only a
        // server-minted cursor and no in-memory history. The page must render,
        // its first/previous buttons must reflect that it is not the first page,
        // and previous must page back using a server-minted token (never a
        // constructed one), exactly as gulducat's older-server case requires.
        const pageSize = 5;
        const total = 15; // three pages: [15..11], [10..6], [5..1]
        localStorage.setItem('nomadPageSize', pageSize.toString());
        createJobs(this.server, total);

        // Build the second page's start token the way the server mints it,
        // "<modifyIndex>.<namespace>.<id>", then open it cold.
        const boundary = this.server.db.jobs.findBy({ modifyIndex: 10 });
        const cursorAt = `10.default.${boundary.id}`;
        await JobsList.visit({ cursorAt });

        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        assert.deepEqual(
          modifyIndexes(),
          [10, 9, 8, 7, 6],
          'the shared cursor renders its page on cold load',
        );
        assert
          .dom('[data-test-pager="previous"]')
          .isNotDisabled('previous is enabled: this is not the first page');
        assert
          .dom('[data-test-pager="first"]')
          .isNotDisabled('first is enabled: this is not the first page');

        await click('[data-test-pager="previous"]');
        assert.deepEqual(
          modifyIndexes(),
          [15, 14, 13, 12, 11],
          'previous from a cold cursor pages back to the first page',
        );
        assert
          .dom('[data-test-pager="previous"]')
          .isDisabled('previous is disabled once back on the first page');

        localStorage.removeItem('nomadPageSize');
      });

      test('paging backward and to the last page keeps the active filter applied', async function (assert) {
        // prev and last page via the reverse query, which must carry the same
        // filter as the forward query. Without it, paging back or jumping to
        // last would page over the unfiltered set and surface jobs the filter
        // excludes. Interleave two types so an unfiltered reverse query would
        // return different rows than a filtered one.
        const pageSize = 5;
        localStorage.setItem('nomadPageSize', pageSize.toString());
        for (let i = 1; i <= 15; i++) {
          this.server.create('job', {
            namespaceId: 'default',
            type: i % 2 === 1 ? 'service' : 'batch',
            modifyIndex: i,
            createAllocations: false,
            shallow: true,
          });
        }

        // Eight service jobs (odd modify indexes) split into [15,13,11,9,7] and
        // [5,3,1]; the interleaved batch jobs must never appear.
        await JobsList.visit({ filter: 'Type == service' });

        const modifyIndexes = () =>
          Array.from(document.querySelectorAll('.job-row')).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );

        assert.deepEqual(
          modifyIndexes(),
          [15, 13, 11, 9, 7],
          'first page shows only filtered jobs',
        );

        await click('[data-test-pager="next"]');
        assert.deepEqual(
          modifyIndexes(),
          [5, 3, 1],
          'next stays within the filtered set',
        );

        await click('[data-test-pager="previous"]');
        assert.deepEqual(
          modifyIndexes(),
          [15, 13, 11, 9, 7],
          'previous pages back over the filtered set, not the full list',
        );

        await click('[data-test-pager="last"]');
        assert.deepEqual(
          modifyIndexes(),
          [9, 7, 5, 3, 1],
          'last jumps to the final filtered page, not the full list',
        );

        localStorage.removeItem('nomadPageSize');
      });
    });
    module('Live updates are reflected in the list', function () {
      test('When you have live updates enabled, the list updates when new jobs are created', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 10);
        await JobsList.visit();
        assert.dom('.job-row').exists({ count: 10 });
        let rows = document.querySelectorAll('.job-row');
        assert.deepEqual(rows.length, 10, 'List is still 10 rows');
        let modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(10)
            .fill()
            .map((_, i) => i + 1)
            .reverse(),
          'Jobs are sorted by modify index',
        );
        assert.dom('[data-test-pager="next"]').isDisabled();

        // Create a new job
        this.server.create('job', {
          namespaceId: 'default',
          resourceSpec: Array(1).fill('M: 256, C: 500'),
          groupAllocCount: 1,
          modifyIndex: 11,
          createAllocations: false,
          shallow: true,
          name: 'new-job',
        });

        const controller = this.owner.lookup('controller:jobs.index');

        let currentParams = {
          per_page: 10,
        };

        // We have to wait for watchJobIDs to trigger the "dueling query" with watchJobs.
        // Since we can't await the watchJobs promise, we set a reasonably short timeout
        // to check the state of the list after the dueling query has completed.
        await controller.watchJobIDs.perform(currentParams, 0);

        let updatedJob = assert.async(); // watch for this to say "My tests oughta be passing by now"
        const duelingQueryUpdateTime = 200;

        assert.timeout(500);

        setTimeout(async () => {
          // Order should now be 11-2
          rows = document.querySelectorAll('.job-row');
          modifyIndexes = Array.from(rows).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );
          assert.deepEqual(
            modifyIndexes,
            Array(10)
              .fill()
              .map((_, i) => i + 2)
              .reverse(),
            'Jobs are sorted by modify index',
          );

          // Simulate one of the on-page jobs getting its modify-index bumped. It should bump to the top of the list.
          let existingJobToUpdate = this.server.db.jobs.findBy(
            (job) => job.modifyIndex === 5,
          );
          this.server.db.jobs.update(existingJobToUpdate.id, {
            modifyIndex: 12,
          });
          await controller.watchJobIDs.perform(currentParams, 0);
          let updatedOnPageJob = assert.async();

          setTimeout(async () => {
            rows = document.querySelectorAll('.job-row');
            modifyIndexes = Array.from(rows).map((row) =>
              parseInt(row.getAttribute('data-test-modify-index')),
            );
            assert.deepEqual(
              modifyIndexes,
              [12, 11, 10, 9, 8, 7, 6, 4, 3, 2],
              'Jobs are sorted by modify index, on-page job moves up to the top, and off-page pending',
            );
            updatedOnPageJob();

            assert.dom('[data-test-pager="next"]').isNotDisabled();

            await click('[data-test-pager="next"]');

            rows = document.querySelectorAll('.job-row');
            assert.deepEqual(rows.length, 1, 'List is now 1 row');
            assert.deepEqual(
              rows[0].getAttribute('data-test-modify-index'),
              '1',
              'Job is the first job, now pushed to the second page',
            );
          }, duelingQueryUpdateTime);
          updatedJob();
        }, duelingQueryUpdateTime);

        localStorage.removeItem('nomadPageSize');
      });
      test('When you have live updates disabled, the list does not update, but prompts you to refresh', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        localStorage.setItem('nomadLiveUpdateJobsIndex', 'false');
        createJobs(this.server, 10);
        await JobsList.visit();
        assert.dom('[data-test-updates-pending-button]').doesNotExist();

        let rows = document.querySelectorAll('.job-row');
        assert.deepEqual(rows.length, 10, 'List is still 10 rows');
        let modifyIndexes = Array.from(rows).map((row) =>
          parseInt(row.getAttribute('data-test-modify-index')),
        );
        assert.deepEqual(
          modifyIndexes,
          Array(10)
            .fill()
            .map((_, i) => i + 1)
            .reverse(),
          'Jobs are sorted by modify index',
        );

        // Create a new job
        this.server.create('job', {
          namespaceId: 'default',
          resourceSpec: Array(1).fill('M: 256, C: 500'),
          groupAllocCount: 1,
          modifyIndex: 11,
          createAllocations: false,
          shallow: true,
          name: 'new-job',
        });

        const controller = this.owner.lookup('controller:jobs.index');

        let currentParams = {
          per_page: 10,
        };

        // We have to wait for watchJobIDs to trigger the "dueling query" with watchJobs.
        // Since we can't await the watchJobs promise, we set a reasonably short timeout
        // to check the state of the list after the dueling query has completed.
        await controller.watchJobIDs.perform(currentParams, 0);

        let updatedUnshownJob = assert.async(); // watch for this to say "My tests oughta be passing by now"
        const duelingQueryUpdateTime = 200;

        assert.timeout(500);

        setTimeout(async () => {
          // Order should still be be 10-1
          rows = document.querySelectorAll('.job-row');
          modifyIndexes = Array.from(rows).map((row) =>
            parseInt(row.getAttribute('data-test-modify-index')),
          );
          assert.deepEqual(
            modifyIndexes,
            Array(10)
              .fill()
              .map((_, i) => i + 1)
              .reverse(),
            'Jobs are sorted by modify index, off-page job not showing up yet',
          );
          assert
            .dom('[data-test-updates-pending-button]')
            .exists('The refresh button is present');
          assert
            .dom('[data-test-pager="next"]')
            .isNotDisabled(
              'Next button is enabled in spite of the new job not showing up yet',
            );

          // Simulate one of the on-page jobs getting its modify-index bumped. It should remain in place.
          let existingJobToUpdate = this.server.db.jobs.findBy(
            (job) => job.modifyIndex === 5,
          );
          this.server.db.jobs.update(existingJobToUpdate.id, {
            modifyIndex: 12,
          });
          await controller.watchJobIDs.perform(currentParams, 0);
          let updatedShownJob = assert.async();

          setTimeout(async () => {
            rows = document.querySelectorAll('.job-row');
            modifyIndexes = Array.from(rows).map((row) =>
              parseInt(row.getAttribute('data-test-modify-index')),
            );
            assert.deepEqual(
              modifyIndexes,
              [10, 9, 8, 7, 6, 12, 4, 3, 2, 1],
              'Jobs are sorted by modify index, on-page job remains in-place, and off-page pending',
            );
            assert
              .dom('[data-test-updates-pending-button]')
              .exists('The refresh button is still present');
            assert
              .dom('[data-test-pager="next"]')
              .isNotDisabled('Next button is still enabled');

            // Click the refresh button
            await click('[data-test-updates-pending-button]');
            rows = document.querySelectorAll('.job-row');
            modifyIndexes = Array.from(rows).map((row) =>
              parseInt(row.getAttribute('data-test-modify-index')),
            );
            assert.deepEqual(
              modifyIndexes,
              [12, 11, 10, 9, 8, 7, 6, 4, 3, 2],
              'Jobs are sorted by modify index, after refresh',
            );
            assert
              .dom('[data-test-updates-pending-button]')
              .doesNotExist('The refresh button is gone');
            updatedShownJob();
          }, duelingQueryUpdateTime);
          updatedUnshownJob();
        }, duelingQueryUpdateTime);

        localStorage.removeItem('nomadPageSize');
        localStorage.removeItem('nomadLiveUpdateJobsIndex');
      });
    });
  });

  module('Searching and Filtering', function () {
    module('Search', function () {
      test('Searching reasons about whether you intended a job name or a filter expression', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 10);
        await JobsList.visit();

        await JobsList.search.fillIn('something-that-surely-doesnt-exist');
        // check to see that we fired off a request; check handledRequests to find one with a ?filter in it
        assert.ok(
          this.server.pretender.handledRequests.find((req) =>
            decodeURIComponent(req.url).includes(
              '?filter=Name matches "(?i)something-that-surely-doesnt-exist"',
            ),
          ),
          'A request was made with a filter query param that assumed job name',
        );

        await JobsList.search.fillIn('Namespace == ns-2');

        assert.ok(
          this.server.pretender.handledRequests.find((req) =>
            decodeURIComponent(req.url).includes('?filter=Namespace == ns-2'),
          ),
          'A request was made with a filter query param for a filter expression as typed',
        );

        localStorage.removeItem('nomadPageSize');
      });

      test('Searching by name filters the list', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 10);
        this.server.create('job', {
          name: 'hashi-one',
          id: 'hashi-one',
          modifyIndex: 0,
        });
        this.server.create('job', {
          name: 'hashi-two',
          id: 'hashi-two',
          modifyIndex: 0,
        });
        await JobsList.visit();

        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Initially, 10 jobs are listed without any filters.',
          );
        assert
          .dom('[data-test-job-row="hashi-one"]')
          .doesNotExist(
            'The specific job hashi-one should not appear without filtering.',
          );
        assert
          .dom('[data-test-job-row="hashi-two"]')
          .doesNotExist(
            'The specific job hashi-two should also not appear without filtering.',
          );

        await JobsList.search.fillIn('hashi-one');
        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Only one job should be visible when filtering by the name "hashi-one".',
          );
        assert
          .dom('[data-test-job-row="hashi-one"]')
          .exists(
            'The job hashi-one appears as expected when filtered by name.',
          );
        assert
          .dom('[data-test-job-row="hashi-two"]')
          .doesNotExist(
            'The job hashi-two should not appear when filtering by "hashi-one".',
          );

        await JobsList.search.fillIn('hashi');
        assert
          .dom('.job-row')
          .exists(
            { count: 2 },
            'Two jobs should appear when the filter "hashi" matches both job names.',
          );
        assert
          .dom('[data-test-job-row="hashi-one"]')
          .exists(
            'Job hashi-one is correctly displayed under the "hashi" filter.',
          );
        assert
          .dom('[data-test-job-row="hashi-two"]')
          .exists(
            'Job hashi-two is correctly displayed under the "hashi" filter.',
          );

        await JobsList.search.fillIn('Name == hashi');
        assert
          .dom('.job-row')
          .exists(
            { count: 0 },
            'No jobs should appear when an incorrect filter format "Name == hashi" is used.',
          );

        await JobsList.search.fillIn('');
        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'All jobs reappear when the search filter is cleared.',
          );
        assert
          .dom('[data-test-job-row="hashi-one"]')
          .doesNotExist(
            'The job hashi-one should disappear again when the filter is cleared.',
          );
        assert
          .dom('[data-test-job-row="hashi-two"]')
          .doesNotExist(
            'The job hashi-two should disappear again when the filter is cleared.',
          );

        localStorage.removeItem('nomadPageSize');
      });

      test('Searching by name filters the list case-insensitively', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 10);
        this.server.create('job', {
          name: 'hashi-one',
          id: 'hashi-one',
          modifyIndex: 0,
        });
        this.server.create('job', {
          name: 'Hashi-two',
          id: 'hashi-two',
          modifyIndex: 0,
        });

        await JobsList.visit();

        await JobsList.search.fillIn('Hashi');
        assert.dom('.job-row').exists({ count: 2 });
        assert.dom('[data-test-job-row="hashi-one"]').exists();
        assert.dom('[data-test-job-row="hashi-two"]').exists();
      });

      test('Searching by type filters the list', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        this.server.createList('job', 10, {
          createAllocations: false,
          type: 'service',
          modifyIndex: 10,
        });

        this.server.create('job', {
          id: 'batch-job',
          type: 'batch',
          createAllocations: false,
          modifyIndex: 9,
        });
        this.server.create('job', {
          id: 'system-job',
          type: 'system',
          createAllocations: false,
          modifyIndex: 9,
        });
        this.server.create('job', {
          id: 'sysbatch-job',
          type: 'sysbatch',
          createAllocations: false,
          modifyIndex: 9,
        });
        this.server.create('job', {
          id: 'sysbatch-job-2',
          type: 'sysbatch',
          createAllocations: false,
          modifyIndex: 9,
        });

        await JobsList.visit();
        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Initial setup should show 10 jobs of type "service".',
          );
        assert
          .dom('[data-test-job-type="service"]')
          .exists(
            { count: 10 },
            'All initial jobs are confirmed to be of type "service".',
          );

        await JobsList.search.fillIn('Type == batch');
        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Filtering by "Type == batch" should show exactly one job.',
          );
        assert
          .dom('[data-test-job-type="batch"]')
          .exists(
            { count: 1 },
            'The single job of type "batch" is displayed as expected.',
          );

        await JobsList.search.fillIn('Type == system');
        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Only one job should be displayed when filtering by "Type == system".',
          );
        assert
          .dom('[data-test-job-type="system"]')
          .exists(
            { count: 1 },
            'The job of type "system" appears as expected.',
          );

        await JobsList.search.fillIn('Type == sysbatch');
        assert
          .dom('.job-row')
          .exists(
            { count: 2 },
            'Two jobs should be visible under the filter "Type == sysbatch".',
          );
        assert
          .dom('[data-test-job-type="sysbatch"]')
          .exists(
            { count: 2 },
            'Both jobs of type "sysbatch" are correctly displayed.',
          );

        await JobsList.search.fillIn('Type contains sys');
        assert
          .dom('.job-row')
          .exists(
            { count: 3 },
            'Filter "Type contains sys" should show three jobs.',
          );
        assert
          .dom('[data-test-job-type="sysbatch"]')
          .exists(
            { count: 2 },
            'Two jobs of type "sysbatch" match the "sys" substring.',
          );
        assert
          .dom('[data-test-job-type="system"]')
          .exists(
            { count: 1 },
            'One job of type "system" matches the "sys" substring.',
          );

        await JobsList.search.fillIn('Type != service');
        assert
          .dom('.job-row')
          .exists(
            { count: 4 },
            'Four jobs should be visible when excluding type "service".',
          );
        assert
          .dom('[data-test-job-type="batch"]')
          .exists({ count: 1 }, 'One batch job is visible.');
        assert
          .dom('[data-test-job-type="system"]')
          .exists({ count: 1 }, 'One system job is visible.');
        assert
          .dom('[data-test-job-type="sysbatch"]')
          .exists({ count: 2 }, 'Two sysbatch jobs are visible.');

        // Next/Last buttons are disabled when searching for the 10 services bc there's just 10
        await JobsList.search.fillIn('Type == service');
        assert.dom('.job-row').exists({ count: 10 });
        assert.dom('[data-test-job-type="service"]').exists({ count: 10 });
        assert
          .dom('[data-test-pager="next"]')
          .isDisabled(
            'The next page button should be disabled when all jobs fit on one page.',
          );
        assert
          .dom('[data-test-pager="last"]')
          .isDisabled(
            'The last page button should also be disabled under the same conditions.',
          );

        // But if we disinclude sysbatch we'll have 12, so next/last should be clickable
        await JobsList.search.fillIn('Type != sysbatch');
        assert.dom('.job-row').exists({ count: 10 });
        assert
          .dom('[data-test-pager="next"]')
          .isNotDisabled(
            'The next page button should be enabled when not all jobs are shown on one page.',
          );
        assert
          .dom('[data-test-pager="last"]')
          .isNotDisabled('The last page button should be enabled as well.');

        localStorage.removeItem('nomadPageSize');
      });

      test('Searching with a bad filter expression gives hints', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        createJobs(this.server, 10);
        await JobsList.visit();

        // Try with "type" instead of "Type"
        await JobsList.search.fillIn('type == foo');
        assert
          .dom('[data-test-empty-jobs-list]')
          .includesText(
            'No jobs match your current filter selection: type == foo',
          );
        assert.dom('[data-test-filter-correction]').exists();

        await JobsList.search.fillIn('foo != bar');
        assert
          .dom('[data-test-empty-jobs-list]')
          .includesText('Did you mistype a key?');
        assert.dom('[data-test-filter-suggestion]').exists();

        await JobsList.search.fillIn('Name == surelyDoesntExist');
        assert
          .dom('[data-test-empty-jobs-list]')
          .includesText(
            'No jobs match your current filter selection: Name == surelyDoesntExist',
          );
        assert.dom('[data-test-filter-random-suggestion]').exists();

        localStorage.removeItem('nomadPageSize');
      });
    });
    module('Filtering', function () {
      test('Filtering by namespace filters the list', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');

        this.server.create('namespace', {
          id: 'default',
          name: 'default',
        });

        this.server.create('namespace', {
          id: 'ns-2',
          name: 'ns-2',
        });

        this.server.createList('job', 10, {
          createAllocations: false,
          namespaceId: 'default',
          modifyIndex: 10,
        });

        this.server.create('job', {
          id: 'ns-2-job',
          namespaceId: 'ns-2',
          createAllocations: false,
          modifyIndex: 9,
        });

        // By default, start without a namespace filter applied
        await JobsList.visit();
        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Initial setup should show 10 jobs in the default namespace.',
          );
        assert
          .dom('[data-test-job-row="ns-2-job"]')
          .doesNotExist(
            'The job in the ns-2 namespace should not appear without filtering.',
          );

        assert
          .dom('[data-test-pager="next"]')
          .isNotDisabled(
            '11 jobs on "All" namespace, so second page is available',
          );

        // Toggle ns-2 namespace
        await JobsList.facets.namespace.toggle();
        await JobsList.facets.namespace.options[1].toggle();

        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Only one job should be visible when filtering by the ns-2 namespace.',
          );
        assert
          .dom('[data-test-job-row="ns-2-job"]')
          .exists(
            'The job in the ns-2 namespace appears as expected when filtered.',
          );

        // Switch to default namespace
        await JobsList.facets.namespace.options[1].toggle(); //ns-2 off
        await JobsList.facets.namespace.options[0].toggle(); //default on

        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'All jobs reappear when the search filter is cleared.',
          );
        assert
          .dom('[data-test-job-row="ns-2-job"]')
          .doesNotExist(
            'The job in the ns-2 namespace should disappear when the filter is cleared.',
          );

        assert
          .dom('[data-test-pager="next"]')
          .isDisabled(
            '10 jobs in "Default" namespace, so second page is not available',
          );

        // Turn both on
        await JobsList.facets.namespace.options[1].toggle(); //ns-2 on, default was already on

        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Both-on should show 10 jobs in the default namespace.',
          );
        assert
          .dom('[data-test-job-row="ns-2-job"]')
          .doesNotExist(
            'The job in the ns-2 namespace should not appear on the first page.',
          );

        assert
          .dom('[data-test-pager="next"]')
          .isNotDisabled(
            '11 jobs with both namespaces filtered, so second page is available',
          );

        localStorage.removeItem('nomadPageSize');
      });
      test('Namespace filter options can be filtered', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        this.server.create('namespace', {
          id: 'default',
          name: 'default',
        });
        this.server.create('namespace', {
          id: 'Bonderman',
          name: 'Bonderman',
        });
        this.server.create('namespace', {
          id: 'Robertson',
          name: 'Robertson',
        });
        this.server.create('namespace', {
          id: 'Rogers',
          name: 'Rogers',
        });
        this.server.create('namespace', {
          id: 'Verlander',
          name: 'Verlander',
        });
        this.server.create('namespace', {
          id: 'Miner',
          name: 'Miner',
        });
        this.server.createList('job', 3, {
          createAllocations: false,
          namespaceId: 'default',
          modifyIndex: 10,
        });
        this.server.createList('job', 3, {
          createAllocations: false,
          namespaceId: 'Bonderman',
          modifyIndex: 10,
        });
        this.server.createList('job', 2, {
          createAllocations: false,
          namespaceId: 'Verlander',
          modifyIndex: 10,
        });
        this.server.createList('job', 2, {
          createAllocations: false,
          namespaceId: 'Rogers',
          modifyIndex: 10,
        });
        await JobsList.visit();

        await JobsList.facets.namespace.toggle();
        assert.dom('[data-test-namespace-filter-searchbox]').exists();
        // and it should be focused
        assert.dom('[data-test-namespace-filter-searchbox]').isFocused();
        // and there should be 6 things there
        assert.dom('[data-test-dropdown-option]').exists({ count: 6 });
        await typeIn('[data-test-namespace-filter-searchbox]', 'Bonderman');
        assert.dom('[data-test-dropdown-option]').exists({ count: 1 });
        document.querySelector('[data-test-namespace-filter-searchbox]').value =
          ''; // clear
        await typeIn('[data-test-namespace-filter-searchbox]', 'n');
        assert.dom('[data-test-dropdown-option]').exists({ count: 4 });
      });
      test('Namespace filter only shows up if the server has more than one namespace', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');

        this.server.create('namespace', {
          id: 'default',
          name: 'default',
        });

        this.server.createList('job', 10, {
          createAllocations: false,
          namespaceId: 'default',
          modifyIndex: 10,
        });

        await JobsList.visit();
        assert
          .dom('[data-test-facet="Namespace"]')
          .doesNotExist(
            'Namespace filter should not appear with only one namespace.',
          );

        this.server.create('namespace', {
          id: 'Bonderman',
          name: 'Bonderman',
        });

        await visit('/clients'); // go to another page to force a full refresh
        await JobsList.visit();

        assert
          .dom('[data-test-facet="Namespace"]')
          .exists(
            'Namespace filter should appear with more than one namespace.',
          );

        localStorage.removeItem('nomadPageSize');
      });
      test('Filtering by status filters the list', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        this.server.createList('job', 10, {
          createAllocations: false,
          status: 'running',
          modifyIndex: 10,
        });

        this.server.create('job', {
          id: 'pending-job',
          status: 'pending',
          createAllocations: false,
          modifyIndex: 9,
        });

        this.server.create('job', {
          id: 'dead-job',
          status: 'dead',
          createAllocations: false,
          modifyIndex: 8,
        });

        await JobsList.visit();
        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Initial setup should show 10 jobs in the "running" status.',
          );
        assert
          .dom('[data-test-job-row="pending-job"]')
          .doesNotExist(
            'The job in the "pending" status should not appear without filtering.',
          );
        assert
          .dom('[data-test-pager="next"]')
          .isNotDisabled(
            '10 jobs in "running" status, so second page is available',
          );

        await JobsList.facets.status.toggle();
        await JobsList.facets.status.options[0].toggle(); // pending

        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Only one job should be visible when filtering by the "pending" status.',
          );
        assert
          .dom('[data-test-job-row="pending-job"]')
          .exists(
            'The job in the "pending" status appears as expected when filtered.',
          );

        assert
          .dom('[data-test-pager="next"]')
          .isDisabled(
            '1 job in "pending" status, so second page is not available',
          );

        await JobsList.facets.status.options[2].toggle(); // dead
        assert
          .dom('.job-row')
          .exists(
            { count: 2 },
            'Two jobs should be visible when the "dead" filter is added',
          );
        assert
          .dom('[data-test-job-row="dead-job"]')
          .exists(
            { count: 1 },
            'The job in the "dead" status appears as expected when filtered.',
          );

        localStorage.removeItem('nomadPageSize');
      });

      test('Filtering by a dynamically-generated facet: data-test-facet="Node Pool"', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');

        this.server.create('node-pool', {
          id: 'pool-1',
          name: 'pool-1',
        });
        this.server.create('node-pool', {
          id: 'pool-2',
          name: 'pool-2',
        });

        this.server.createList('job', 10, {
          createAllocations: false,
          nodePool: 'pool-1',
          modifyIndex: 10,
        });

        this.server.create('job', {
          id: 'pool-2-job',
          nodePool: 'pool-2',
          createAllocations: false,
          modifyIndex: 9,
        });

        await JobsList.visit();
        assert
          .dom('.job-row')
          .exists(
            { count: 10 },
            'Initial setup should show 10 jobs in the "pool-1" node pool.',
          );
        assert
          .dom('[data-test-job-row="pool-2-job"]')
          .doesNotExist(
            'The job in the "pool-2" node pool should not appear without filtering.',
          );
        await JobsList.facets.nodePool.toggle();

        await JobsList.facets.nodePool.options[2].toggle(); // pool-2
        assert
          .dom('.job-row')
          .exists(
            { count: 1 },
            'Only one job should be visible when filtering by the "pool-2" node pool.',
          );
        assert
          .dom('[data-test-job-row="pool-2-job"]')
          .exists(
            'The job in the "pool-2" node pool appears as expected when filtered.',
          );

        localStorage.removeItem('nomadPageSize');
      });

      test('Combined Filtering and Searching', async function (assert) {
        localStorage.setItem('nomadPageSize', '10');
        // 2 service, 1 batch, 1 system, 1 sysbatch
        // 3 running, 1 dead, 1 pending
        this.server.create('job', {
          id: 'job1',
          name: 'Alpha Processing',
          type: 'batch',
          status: 'running',
        });
        this.server.create('job', {
          id: 'job2',
          name: 'Beta Calculation',
          type: 'service',
          status: 'dead',
        });
        this.server.create('job', {
          id: 'job3',
          name: 'Gamma Analysis',
          type: 'sysbatch',
          status: 'pending',
        });
        this.server.create('job', {
          id: 'job4',
          name: 'Delta Research',
          type: 'system',
          status: 'running',
        });
        this.server.create('job', {
          id: 'job5',
          name: 'Epsilon Development',
          type: 'service',
          status: 'running',
        });

        // All 5 jobs show up by default
        await JobsList.visit();
        assert.dom('.job-row').exists({ count: 5 }, 'All 5 jobs are visible');

        // Toggle type to "service", should see 2 jobs
        await JobsList.facets.type.toggle();
        await JobsList.facets.type.options[1].toggle();
        assert
          .dom('.job-row')
          .exists({ count: 2 }, 'Two service jobs are visible');

        // additionally, enable "batch" type
        await JobsList.facets.type.options[0].toggle();
        assert
          .dom('.job-row')
          .exists(
            { count: 3 },
            'Three jobs are visible with service and batch types',
          );
        assert.dom('[data-test-job-row="job1"]').exists();
        assert.dom('[data-test-job-row="job2"]').exists();
        assert.dom('[data-test-job-row="job5"]').exists();

        // additionally, enable "running" status to filter down to just the running ones
        await JobsList.facets.status.toggle();
        await JobsList.facets.status.options[1].toggle();
        assert
          .dom('.job-row')
          .exists({ count: 2 }, 'Two running service/batch jobs are visible');
        assert.dom('[data-test-job-row="job1"]').exists();
        assert.dom('[data-test-job-row="job5"]').exists();
        assert.dom('[data-test-job-row="job2"]').doesNotExist();

        // additionally, perform a search for Name != "Alpha Processing"
        await JobsList.search.fillIn('Name != "Alpha Processing"');
        assert
          .dom('.job-row')
          .exists({ count: 1 }, 'One running service job is visible');
        assert.dom('[data-test-job-row="job5"]').exists();
        assert.dom('[data-test-job-row="job1"]').doesNotExist();
      });
    });
  });
});

/**
 *
 * @param {*} server
 * @param {number} jobsToCreate
 */
function createJobs(server, jobsToCreate) {
  for (let i = 0; i < jobsToCreate; i++) {
    server.create('job', {
      namespaceId: 'default',
      resourceSpec: Array(1).fill('M: 256, C: 500'),
      groupAllocCount: 1,
      modifyIndex: i + 1,
      createAllocations: false,
      shallow: true,
    });
  }
}

async function facetOptions(assert, beforeEach, facet, expectedOptions) {
  await beforeEach.call(this);
  await facet.toggle();

  let expectation;
  if (typeof expectedOptions === 'function') {
    expectation = expectedOptions.call(this, this.server.db.jobs);
  } else {
    expectation = expectedOptions;
  }

  assert.deepEqual(
    facet.options.map((option) => option.label.trim()),
    expectation,
    'Options for facet are as expected',
  );
}

function testFacet(
  label,
  { facet, paramName, beforeEach, filter, expectedOptions, dynamicStrings },
) {
  test(`the ${label} facet has the correct options`, async function (assert) {
    await facetOptions.call(this, assert, beforeEach, facet, expectedOptions);
  });

  test(`the ${label} facet filters the jobs list by ${label}`, async function (assert) {
    let option;

    await beforeEach.call(this);
    await facet.toggle();

    option = facet.options.objectAt(0);
    await option.toggle();

    const selection = [option.label];
    const expectedJobs = this.server.db.jobs
      .filter((job) => filter(job, selection))
      .sortBy('modifyIndex')
      .reverse();

    JobsList.jobs.forEach((job, index) => {
      assert.deepEqual(
        job.id,
        expectedJobs[index].id,
        `Job at ${index} is ${expectedJobs[index].id}`,
      );
    });
  });

  test(`selecting multiple options in the ${label} facet results in a broader search`, async function (assert) {
    faker.seed(2);
    const selection = [];

    await beforeEach.call(this);
    await facet.toggle();

    const option1 = facet.options.objectAt(0);
    const option2 = facet.options.objectAt(1);
    await option1.toggle();
    selection.push(option1.label);
    await option2.toggle();
    selection.push(option2.label);

    const expectedJobs = this.server.db.jobs
      .filter((job) => filter(job, selection))
      .sortBy('modifyIndex')
      .reverse();

    JobsList.jobs.forEach((job, index) => {
      assert.deepEqual(
        job.id,
        expectedJobs[index].id,
        `Job at ${index} is ${expectedJobs[index].id}`,
      );
    });
  });

  test(`selecting options in the ${label} facet updates the ${paramName} query param`, async function (assert) {
    const selection = [];

    await beforeEach.call(this);
    await facet.toggle();

    const option1 = facet.options.objectAt(0);
    const option2 = facet.options.objectAt(1);
    await option1.toggle();
    selection.push(option1.label);
    await option2.toggle();
    selection.push(option2.label);

    selection.forEach((selection) => {
      let capitalizedParamName =
        paramName.charAt(0).toUpperCase() + paramName.slice(1);
      // allowing for the possibility of "-" or other characters in the string, we wrap the filter parameter in quotes for namespaces and node pools
      assert.ok(
        currentURL().includes(
          dynamicStrings
            ? encodeURIComponent(`${capitalizedParamName} == "${selection}"`)
            : encodeURIComponent(`${capitalizedParamName} == ${selection}`),
        ),
        `URL has the correct query param key and value for ${selection}`,
      );
    });
  });
}
