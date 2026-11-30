// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';

export const UserId = z
  .string()
  .regex(/^usr_[0-9a-f]{32}$/)
  .brand<'UserId'>();
export type UserId = z.infer<typeof UserId>;

export const OrgId = z
  .string()
  .regex(/^org_[0-9a-f]{32}$/)
  .brand<'OrgId'>();
export type OrgId = z.infer<typeof OrgId>;

export const LicenseId = z
  .string()
  .regex(/^lic_[0-9a-f]{32}$/)
  .brand<'LicenseId'>();
export type LicenseId = z.infer<typeof LicenseId>;

export const RequestId = z
  .string()
  .regex(/^req_[0-9a-f]{32}$/)
  .brand<'RequestId'>();
export type RequestId = z.infer<typeof RequestId>;
