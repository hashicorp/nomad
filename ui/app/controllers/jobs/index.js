/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import Controller from '@ember/controller';
import { service } from '@ember/service';
import { action, computed, set } from '@ember/object';
import { tracked } from '@glimmer/tracking';
import localStorageProperty from 'nomad-ui/utils/properties/local-storage';
import { restartableTask, timeout } from 'ember-concurrency';
import { macroCondition, isTesting } from '@embroider/macros';

// eslint-disable-next-line no-unused-vars
import JobModel from '../../models/job';

const JOB_LIST_THROTTLE = 5000;
const JOB_DETAILS_THROTTLE = 1000;

/**
 * A superseded query is aborted on every requery and page change. An abort
 * before the response headers rejects with a DOMException named 'AbortError',
 * but an abort during the body read is JSON-parsed by ember-data and surfaces
 * as a SyntaxError. The request's own signal is the reliable source of truth.
 * @param {Error} e
 * @param {AbortController} abortController
 * @returns {boolean}
 */
function isAbort(e, abortController) {
  return abortController.signal.aborted || e?.name === 'AbortError';
}

export default class JobsIndexController extends Controller {
  @service router;
  @service system;
  @service store;
  @service userSettings;
  @service watchList;
  @service notifications;

  @tracked pageSize;

  constructor() {
    super(...arguments);
    this.pageSize = this.userSettings.pageSize;
    this.rawSearchText = this.searchText || '';
  }

  queryParams = ['cursorAt', 'pageSize', 'filter'];

  isForbidden = false;

  @tracked jobQueryIndex = 0;
  @tracked jobAllocsQueryIndex = 0;

  get tableColumns() {
    return [
      'name',
      this.system.shouldShowNamespaces ? 'namespace' : null,
      'status',
      'type',
      this.system.shouldShowNodepools ? 'node pool' : null, // TODO: implement on system service
      'running allocations',
    ]
      .filter((c) => !!c)
      .map((c) => {
        return {
          label: c.charAt(0).toUpperCase() + c.slice(1),
          width: c === 'running allocations' ? '200px' : undefined,
        };
      });
  }

  @tracked jobs = [];
  @tracked jobIDs = [];
  @tracked pendingJobs = null;
  @tracked pendingJobIDs = null;

  /**
   * Trigger can either be the pointer event itself, or if the keyboard shorcut was used, the html element corresponding to the job.
   * @param {JobModel} job
   * @param {PointerEvent|HTMLElement} trigger
   */
  @action
  gotoJob(job, trigger) {
    // Don't navigate if the user clicked on a link; this will happen with modifier keys like cmd/ctrl on the link itself
    if (
      trigger instanceof PointerEvent &&
      /** @type {HTMLElement} */ (trigger.target).tagName === 'A'
    ) {
      return;
    }
    this.router.transitionTo('jobs.job.index', job.idWithNamespace);
  }

  @action
  goToRun() {
    this.router.transitionTo('jobs.run');
  }

  // #region pagination
  // cursorAt is the opaque page-start token for the current page; it is always
  // a string or undefined (never null, which unlike undefined is not omitted
  // from the query string). undefined means the first page, which has no cursor.
  @tracked cursorAt;
  @tracked nextToken; // route sets this when new data is fetched

  // onFirstPage drives the disabled state of the first/previous buttons. "prev"
  // lands on a server-minted cursor rather than an empty one, so being on the
  // first page can't be read from cursorAt alone; reachedStart probes for it.
  @tracked onFirstPage = true;

  /**
   * @param {"prev"|"next"|"first"|"last"} page
   */
  @action async handlePageChange(page) {
    // reset indexes
    this.jobQueryIndex = 0;
    this.jobAllocsQueryIndex = 0;

    if (page === 'prev') {
      if (!this.cursorAt) {
        return;
      }
      // A reverse query seeded at the current page's first job returns the
      // previous page's start token as meta.nextToken. Keep only that token and
      // render forward, discarding the returned jobs. This never constructs a
      // cursor and works from a cold cursorAt (refresh / shared URL), since it
      // reads the query param rather than in-memory history. Landing on the
      // first page drops the cursor so it re-reads from the top and picks up
      // jobs created since.
      const prevPage = await this.loadReverse({ next_token: this.cursorAt });
      const token = prevPage.meta.nextToken || undefined;
      const atStart = await this.reachedStart(token);
      this.cursorAt = atStart ? undefined : token;
      this.onFirstPage = atStart;
    } else if (page === 'next') {
      if (!this.nextToken) {
        return;
      }
      this.cursorAt = this.nextToken; // server-minted
      this.onFirstPage = false;
    } else if (page === 'first') {
      this.cursorAt = undefined;
      this.onFirstPage = true;
    } else if (page === 'last') {
      // Reverse-walk from the end for one fewer than a page so the server's
      // meta.nextToken lands on the first job of the last full page, then reuse
      // that minted token. Asking for a full page would overshoot by one and
      // strand the oldest job on a page of its own. This keeps every cursor
      // server-minted (nothing constructed here), which also lets the list page
      // against an older backend that mints the legacy token format.
      const lastPage = await this.loadReverse({
        per_page: Math.max(this.pageSize - 1, 1),
      });
      this.cursorAt = lastPage.meta.nextToken || undefined;
      this.onFirstPage = false;
    }
  }

  // reachedStart reports whether cursorAt points at the first page. A per_page=1
  // reverse probe from the cursor returns an empty nextToken only when nothing
  // is newer than it, which is true exactly on the first page.
  async reachedStart(cursorAt) {
    if (!cursorAt) {
      return true;
    }
    const probe = await this.loadReverse({ next_token: cursorAt, per_page: 1 });
    return !probe.meta.nextToken;
  }

  @action handlePageSizeChange(size) {
    this.pageSize = size;
    // Page boundaries depend on page size, so the current cursor no longer lines
    // up once it changes. Reset to the first page rather than page from a stale
    // cursor.
    this.cursorAt = undefined;
    this.onFirstPage = true;
  }

  get pendingJobIDDiff() {
    return (
      this.pendingJobIDs &&
      JSON.stringify(
        this.pendingJobIDs.map((j) => `${j.namespace}.${j.id}`),
      ) !== JSON.stringify(this.jobIDs.map((j) => `${j.namespace}.${j.id}`))
    );
  }

  /**
   * Manually, on click, update jobs from pendingJobs
   * when live updates are disabled (via nomadLiveUpdateJobsIndex)
   */
  @restartableTask *updateJobList() {
    this.jobs = this.pendingJobs;
    this.pendingJobs = null;
    this.jobIDs = this.pendingJobIDs;
    this.pendingJobIDs = null;
    yield this.watchJobs.perform(
      this.jobIDs,
      macroCondition(isTesting()) ? 0 : JOB_DETAILS_THROTTLE,
    );
  }

  /**
   * In case the user wants to specifically stop polling for new jobs
   */
  @action pauseJobFetching() {
    let notification = this.notifications.queue.find(
      (n) => n.title === 'Error fetching jobs',
    );
    if (notification) {
      notification.destroyMessage();
    }
    this.watchList.jobsIndexIDsController.abort();
    this.watchList.jobsIndexDetailsController.abort();
    this.watchJobIDs.cancelAll();
    this.watchJobs.cancelAll();
  }

  @action restartJobList() {
    this.showingCachedJobs = false;
    let notification = this.notifications.queue.find(
      (n) => n.title === 'Error fetching jobs',
    );
    if (notification) {
      notification.destroyMessage();
    }
    this.watchList.jobsIndexIDsController.abort();
    this.watchList.jobsIndexDetailsController.abort();
    this.watchJobIDs.cancelAll();
    this.watchJobs.cancelAll();
    this.watchJobIDs.perform({}, JOB_LIST_THROTTLE);
    this.watchJobs.perform(this.jobIDs, JOB_DETAILS_THROTTLE);
  }

  @localStorageProperty('nomadLiveUpdateJobsIndex', true) liveUpdatesEnabled;

  // #endregion pagination

  //#region querying

  /**
   *
   * Let the user know that there was difficulty fetching jobs, but don't overload their screen with notifications.
   * Set showingCachedJobs to tell the template to prompt them to extend timeouts
   * @param {Error} e
   */
  notifyFetchError(e) {
    const errorDetails = /** @type {any} */ (e).errors;
    const errors = errorDetails?.toArray?.() || errorDetails || [];
    const firstError = errors[0] || {};
    this.notifications.add({
      title: 'Error fetching jobs',
      message: `The backend returned an error with status ${firstError.status} while fetching jobs`,
      color: 'critical',
      sticky: true,
      preventDuplicates: true,
    });
    // Specific check for a proxy timeout error
    if (
      !this.showingCachedJobs &&
      (firstError.status === '502' || firstError.status === '504')
    ) {
      this.showingCachedJobs = true;
    }
  }

  @tracked showingCachedJobs = false;

  jobQuery(params) {
    this.watchList.jobsIndexIDsController.abort();
    const abortController = new AbortController();
    this.watchList.jobsIndexIDsController = abortController;

    return this.store
      .query('job', params, {
        adapterOptions: {
          abortController,
        },
      })
      .then((jobs) => {
        this.showingCachedJobs = false;
        return jobs;
      })
      .catch((e) => {
        if (!isAbort(e, abortController)) {
          console.log('error fetching job ids', e);
          this.notifyFetchError(e);
        }
        if (this.jobs?.length) {
          return this.jobs;
        }
        return;
      });
  }

  jobAllocsQuery(params) {
    this.watchList.jobsIndexDetailsController.abort();
    const abortController = new AbortController();
    this.watchList.jobsIndexDetailsController = abortController;
    params.namespace = '*';
    return this.store
      .query('job', params, {
        adapterOptions: {
          method: 'POST',
          abortController,
        },
      })
      .catch((e) => {
        if (!isAbort(e, abortController)) {
          console.log('error fetching job allocs', e);
          this.notifyFetchError(e);
        }
        if (this.jobs?.length) {
          return this.jobs;
        }
        return;
      });
  }

  // Reverse query used by prev (to read the previous page's start token from
  // meta.nextToken) and by last (to fetch the final page). next_token defaults
  // to undefined, which "last" uses to walk back from the end of the list. The
  // filter and namespace must match the forward query the route builds, or
  // paging back / jumping to last would page over a different set than the one
  // on screen and surface jobs the filter excludes.
  async loadReverse({ next_token = undefined, per_page = this.pageSize } = {}) {
    const params = { next_token, per_page, reverse: true, namespace: '*' };
    if (this.filter) {
      params.filter = this.filter;
    }
    return this.store.query('job', params, {
      adapterOptions: { method: 'GET' },
    });
  }

  @restartableTask *watchJobIDs(
    params,
    throttle = macroCondition(isTesting()) ? 0 : JOB_LIST_THROTTLE,
  ) {
    while (true) {
      let currentParams = params || {};
      currentParams.index = this.jobQueryIndex;
      const newJobs = yield this.jobQuery(currentParams, {});
      if (newJobs) {
        const meta = newJobs.meta;

        if (meta?.index) {
          this.jobQueryIndex = meta.index;
        }

        if (meta?.nextToken) {
          this.nextToken = meta.nextToken;
        } else {
          this.nextToken = null;
        }

        const jobIDs = newJobs.map((job) => ({
          id: job.plainId,
          namespace: job.belongsTo('namespace').id(),
        }));

        const okayToJostle = this.liveUpdatesEnabled;
        if (okayToJostle) {
          this.jobIDs = jobIDs;
          this.watchList.jobsIndexDetailsController.abort();
          this.jobAllocsQueryIndex = 0;
          this.watchList.jobsIndexDetailsController = new AbortController();
          this.watchJobs.perform(jobIDs, throttle);
        } else {
          this.pendingJobIDs = jobIDs;
          this.pendingJobs = newJobs;
        }
        if (macroCondition(isTesting())) {
          break;
        }
        yield timeout(throttle);
      } else {
        if (macroCondition(isTesting())) {
          break;
        }
        // This returns undefined on page change / cursorAt change, resulting from the aborting of the old query.
        yield timeout(throttle);
        this.watchJobs.perform(this.jobIDs, throttle);
        continue;
      }
      if (macroCondition(isTesting())) {
        break;
      }
    }
  }

  // Called in 3 ways:
  // 1. via the setupController of the jobs index route's model
  // (which can happen both on initial load, and should the queryParams change)
  // 2. via the watchJobIDs task seeing new jobIDs
  // 3. via the user manually clicking to updateJobList()
  @restartableTask *watchJobs(
    jobIDs,
    throttle = macroCondition(isTesting()) ? 0 : JOB_DETAILS_THROTTLE,
  ) {
    while (true) {
      if (jobIDs && jobIDs.length > 0) {
        let jobDetails = yield this.jobAllocsQuery({
          jobs: jobIDs,
          index: this.jobAllocsQueryIndex,
        });
        if (jobDetails) {
          if (jobDetails.meta.index) {
            this.jobAllocsQueryIndex = jobDetails.meta.index;
          }
        }
        this.jobs = jobDetails;
      } else {
        // No jobs have returned, so clear the list
        this.jobs = [];
      }
      yield timeout(throttle);
      if (macroCondition(isTesting())) {
        break;
      }
    }
  }
  //#endregion querying

  //#region filtering and searching

  @tracked statusFacet = {
    label: 'Status',
    options: [
      {
        key: 'pending',
        string: 'Status == pending',
        checked: false,
      },
      {
        key: 'running',
        string: 'Status == running',
        checked: false,
      },
      {
        key: 'dead',
        string: 'Status == dead',
        checked: false,
      },
    ],
  };

  @tracked typeFacet = {
    label: 'Type',
    options: [
      {
        key: 'batch',
        string: 'Type == batch',
        checked: false,
      },
      {
        key: 'service',
        string: 'Type == service',
        checked: false,
      },
      {
        key: 'system',
        string: 'Type == system',
        checked: false,
      },
      {
        key: 'sysbatch',
        string: 'Type == sysbatch',
        checked: false,
      },
    ],
  };

  @tracked nodePoolFacet = {
    label: 'NodePool',
    options: (this.model.nodePools || []).map((nodePool) => ({
      key: nodePool.name,
      string: `NodePool == "${nodePool.name}"`,
      checked: false,
    })),
    filterable: true,
    filter: '',
  };

  @tracked namespaceFacet = {
    label: 'Namespace',
    options: [
      ...(this.model.namespaces || []).map((ns) => ({
        key: ns.name,
        string: `Namespace == "${ns.name}"`,
        checked: false,
      })),
    ],
    filterable: true,
    filter: '',
  };

  @computed('namespaceFacet.{filter,options}')
  get filteredNamespaceOptions() {
    const filter = String(this.namespaceFacet.filter || '').toLowerCase();
    return this.namespaceFacet.options.filter((ns) =>
      ns.key.toLowerCase().includes(filter),
    );
  }

  @computed('nodePoolFacet.{filter,options}')
  get filteredNodePoolOptions() {
    const filter = String(this.nodePoolFacet.filter || '').toLowerCase();
    return this.nodePoolFacet.options.filter((np) =>
      np.key.toLowerCase().includes(filter),
    );
  }

  @tracked namespaceFilter = '';

  get shownNamespaces() {
    return this.namespaceFacet.options.filter((option) =>
      option.label.toLowerCase().includes(this.namespaceFilter),
    );
  }

  /**
   * Pares down the list of namespaces
   * @param {InputEvent & { target: HTMLInputElement }} event - The input event
   */
  @action filterNamespaces(event) {
    this.namespaceFilter = event.target.value.toLowerCase();
  }

  get filterFacets() {
    let facets = [this.statusFacet, this.typeFacet];
    if (this.system.shouldShowNodepools) {
      facets.push(this.nodePoolFacet);
    }
    // Note: there is a timing problem with using system.shouldShowNamespaces here, and that's
    // due to parseFilter() below depending on this and being called a single time from the route's
    // setupController.
    // The system service's shouldShowNamespaces is a getter, and therefore cannot be made to be async,
    // and since we only want to parseFilter a single time, we can use a simpler check to establish whether
    // we should show the namespace facet, rendering the whole "check checkboxes based on queryParams" logic quicker.
    if ((this.model.namespaces || []).length > 1) {
      facets.push(this.namespaceFacet);
    }
    return facets;
  }

  /**
   * On page load, takes the ?filter queryParam, and extracts it into those
   * properties used by the dropdown filter toggles, and the search text.
   */
  parseFilter() {
    let filterString = this.filter;
    if (!filterString) {
      return;
    }

    const filterParts = filterString.split(' and ');

    let unmatchedFilters = [];

    // For each of those splits, if it starts and ends with (), and if all entries within it have thes ame Propname and operator of ==, populate them into the appropriate dropdown
    // If it doesnt start with and end with (), or if it does but not all entries are the same propname, or not all entries have == operators, populate them into the searchbox

    filterParts.forEach((part) => {
      let matched = false;
      if (part.startsWith('(') && part.endsWith(')')) {
        part = part.slice(1, -1); // trim the parens
        // Check to see if the property name (first word) is one of the ones for which we have a dropdown
        let propName = part.split(' ')[0];
        if (this.filterFacets.find((facet) => facet.label === propName)) {
          // Split along "or" and check that all parts have the same propName
          let facetParts = part.split(' or ');
          let allMatch = facetParts.every((facetPart) =>
            facetPart.startsWith(propName),
          );
          let allEqualityOperators = facetParts.every((facetPart) =>
            facetPart.includes('=='),
          );
          if (allMatch && allEqualityOperators) {
            // Set all the options in the dropdown to checked
            this.filterFacets.forEach((group) => {
              if (group.label === propName) {
                group.options.forEach((option) => {
                  set(option, 'checked', facetParts.includes(option.string));
                });
              }
            });
            matched = true;
          }
        }
      }
      if (!matched) {
        unmatchedFilters.push(part);
      }
    });

    // Combine all unmatched filter parts into the searchText
    this.searchText = unmatchedFilters.join(' and ');
    this.rawSearchText = this.searchText;
  }

  @computed(
    'filterFacets',
    'nodePoolFacet.options.@each.checked',
    'searchText',
    'statusFacet.options.@each.checked',
    'typeFacet.options.@each.checked',
    'namespaceFacet.options.@each.checked',
  )
  get computedFilter() {
    let parts = this.searchText ? [this.searchText] : [];
    this.filterFacets.forEach((group) => {
      let groupParts = [];
      group.options.forEach((option) => {
        if (option.checked) {
          groupParts.push(option.string);
        }
      });
      if (groupParts.length) {
        parts.push(`(${groupParts.join(' or ')})`);
      }
    });
    return parts.join(' and ');
  }

  @action
  toggleOption(option) {
    set(option, 'checked', !option.checked);
    this.updateFilter();
  }

  @action
  updateFilter() {
    this.cursorAt = undefined;
    this.onFirstPage = true;
    this.filter = this.computedFilter;
  }

  @tracked filter = '';
  @tracked searchText = '';
  @tracked rawSearchText = '';

  @action resetFilters() {
    this.searchText = '';
    this.rawSearchText = '';
    this.filterFacets.forEach((group) => {
      group.options.forEach((option) => {
        set(option, 'checked', false);
      });
    });
    this.namespaceFacet?.options.forEach((option) => {
      set(option, 'checked', false);
    });
    this.updateFilter();
  }

  /**
   * Updates the filter based on the input, distinguishing between simple job names and filter expressions.
   * A simple check for operators with surrounding spaces is used to identify filter expressions.
   *
   * @param {string} newFilter
   */
  @action
  updateSearchText(newFilter) {
    if (!newFilter.trim()) {
      this.searchText = '';
      return;
    }

    newFilter = newFilter.trim();

    const operators = [
      '==',
      '!=',
      'contains',
      'not contains',
      'is empty',
      'is not empty',
      'matches',
      'not matches',
      'in',
      'not in',
    ];

    // Check for any operator surrounded by spaces
    let isFilterExpression = operators.some((op) =>
      newFilter.includes(` ${op}`),
    );

    if (isFilterExpression) {
      this.searchText = newFilter;
    } else {
      // If it's a string without a filter operator, assume the user is trying to look up a job name
      this.searchText = `Name matches "(?i)${newFilter}"`;
    }
  }

  get humanizedFilterError() {
    let baseString = `No jobs match your current filter selection: ${this.filter}.`;
    if (this.model.error?.humanized) {
      return `${baseString} ${this.model.error.humanized}`;
    }
    return baseString;
  }

  @action correctFilterKey({ incorrectKey, correctKey }) {
    this.searchText = this.searchText.replace(incorrectKey, correctKey);
    this.rawSearchText = this.searchText;
    this.updateFilter();
  }

  @action suggestFilter({ example }) {
    this.searchText = example;
    this.rawSearchText = this.searchText;
    this.updateFilter();
  }

  // A list of combinatorial filters to show off filter expressions
  // Make use of our various operators, and our various known keys
  @computed('filter')
  get exampleFilter() {
    let examples = [
      '(Status == dead) and (Type != batch)',
      '(Version != 0) and (Namespace == default)',
      '(StatusDescription not contains "progress deadline")',
      '(Region != global) and (NodePool is not empty)',
      '(Namespace != myNamespace) and (Status != running)',
      'NodePool is not empty',
      '(dc1 in Datacenters) or (dc2 in Datacenters)',
    ];
    // In test/Percy environments, pick deterministically so snapshots are stable.
    // In production, keep it random so users discover different filter syntax.
    if (macroCondition(isTesting())) {
      const filter = this.filter || '';
      let hash = 0;
      for (let i = 0; i < filter.length; i++) {
        hash = (hash * 31 + filter.charCodeAt(i)) | 0;
      }
      return examples[Math.abs(hash) % examples.length];
    }
    return examples[Math.floor(Math.random() * examples.length)];
  }

  //#endregion filtering and searching
}
