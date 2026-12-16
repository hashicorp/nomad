/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import ApplicationSerializer from './application';
import classic from 'ember-classic-decorator';

@classic
export default class PolicySerializer extends ApplicationSerializer {
  primaryKey = 'Name';

  normalize(typeHash, hash) {
    hash.ID = hash.Name;
    if (hash.JobACL && Object.values(hash.JobACL).every((value) => !value)) {
      hash.JobACL = null;
    }
    return super.normalize(typeHash, hash);
  }

  serialize(snapshot, options) {
    const hash = super.serialize(snapshot, options);
    hash.ID = hash.Name;
    return hash;
  }
}
