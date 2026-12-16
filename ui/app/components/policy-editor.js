/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { action } from '@ember/object';
import { service } from '@ember/service';
import { alias } from '@ember/object/computed';
import messageFromAdapterError from 'nomad-ui/utils/message-from-adapter-error';

export default class PolicyEditorComponent extends Component {
  @service notifications;
  @service router;
  @service store;

  @alias('args.policy') policy;
  @tracked jobACL = this.args.policy?.jobACL;
  @tracked associationToggled = false;

  jobACLFields = [
    { key: 'Namespace', label: 'Namespace' },
    { key: 'JobID', label: 'Job ID', parent: 'Namespace' },
    { key: 'Group', label: 'Task Group', parent: 'JobID' },
    { key: 'Task', label: 'Task', parent: 'Group' },
  ];

  @action updatePolicyRules(value) {
    this.policy.set('rules', value);
  }

  @action updatePolicyName({ target: { value } }) {
    this.policy.set('name', value);
  }

  @action resetJobACL() {
    this.jobACL = this.policy.jobACL;
    this.associationToggled = false;
  }

  @action toggleJobACL() {
    this.associationToggled = true;
    this.jobACL = this.jobACL
      ? null
      : { Namespace: '', JobID: '', Group: '', Task: '' };
  }

  @action updateJobACLField(field, { target: { value } }) {
    const jobACL = {
      ...this.jobACL,
      [field]: field === 'Namespace' ? value.trim() : value,
    };

    for (const { key, parent } of this.jobACLFields) {
      if (parent && !jobACL[parent]) {
        jobACL[key] = '';
      }
    }

    this.jobACL = jobACL;
  }

  @action async save(e) {
    if (e instanceof Event) {
      e.preventDefault(); // code-mirror "command+enter" submits the form, but doesnt have a preventDefault()
    }
    const policy = this.policy;
    const previousJobACL = policy.jobACL;
    try {
      const nameRegex = '^[a-zA-Z0-9-]{1,128}$';
      if (!policy.name?.match(nameRegex)) {
        throw new Error(
          `Policy name must be 1-128 characters long and can only contain letters, numbers, and dashes.`,
        );
      }
      if (this.jobACL && !this.jobACL.Namespace?.trim()) {
        throw new Error(
          'A namespace is required for a workload identity association.',
        );
      }
      const shouldRedirectAfterSave = policy.isNew;
      // Because we set the ID for adapter/serialization reasons just before save here,
      // that becomes a barrier to our Unique Name validation. So we explicltly exclude
      // the current policy when checking for uniqueness.
      if (
        policy.isNew &&
        this.store
          .peekAll('policy')
          .filter((other) => other !== policy)
          .findBy('name', policy.name)
      ) {
        throw new Error(`A policy with name ${policy.name} already exists.`);
      }
      policy.set('id', policy.name);
      policy.set('jobACL', this.jobACL);
      await policy.save();

      this.notifications.add({
        title: 'Policy Saved',
        color: 'success',
      });

      if (shouldRedirectAfterSave) {
        this.router.transitionTo('administration.policies.policy', policy.id);
      }
    } catch (err) {
      policy.set('jobACL', previousJobACL);
      let message = err.errors?.length
        ? messageFromAdapterError(err)
        : err.message || 'Unknown Error';

      this.notifications.add({
        title: `Error saving Policy ${policy.name}`,
        message,
        color: 'critical',
        sticky: true,
      });
    }
  }
}
