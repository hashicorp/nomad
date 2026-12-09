/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { A } from '@ember/array';
import { get } from '@ember/object';

export default function generateExecUrl(
  router,
  { job, taskGroup, task, allocation },
) {
  const queryParams = {};

  const namespace = get(job, 'namespace.name');
  const region = get(job, 'region');

  if (namespace) {
    queryParams.namespace = namespace;
  }

  if (region) {
    queryParams.region = region;
  }

  if (task) {
    const queryParamsOptions = {
      ...queryParams,
    };

    if (allocation) {
      queryParamsOptions.allocation = get(allocation, 'shortId');
    }

    return router.urlFor(
      'exec.task-group.task',
      get(job, 'plainId'),
      get(taskGroup, 'name'),
      get(task, 'name'),
      {
        queryParams: queryParamsOptions,
      },
    );
  } else if (allocation) {
    if (get(allocation, 'taskGroup.tasks.length') === 1) {
      // Task groups hold their tasks in a fragment array, which has no index access.
      const firstTask = A(get(allocation, 'taskGroup.tasks')).objectAt(0);
      return router.urlFor(
        'exec.task-group.task',
        get(job, 'plainId'),
        get(allocation, 'taskGroup.name'),
        get(firstTask, 'name'),
        {
          queryParams: {
            allocation: get(allocation, 'shortId'),
            ...queryParams,
          },
        },
      );
    } else {
      return router.urlFor(
        'exec.task-group',
        get(job, 'plainId'),
        get(allocation, 'taskGroup.name'),
        {
          queryParams: {
            allocation: get(allocation, 'shortId'),
            ...queryParams,
          },
        },
      );
    }
  } else if (taskGroup) {
    return router.urlFor(
      'exec.task-group',
      get(job, 'plainId'),
      get(taskGroup, 'name'),
      {
        queryParams,
      },
    );
  } else {
    return router.urlFor('exec', get(job, 'plainId'), { queryParams });
  }
}
