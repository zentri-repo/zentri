-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE invoices (
    id uuid PRIMARY KEY,
    customer_id uuid NOT NULL
);

create table if not exists "billing"."Payments" (id uuid);

CREATE UNLOGGED TABLE `audit_log` (id bigint);

CREATE TEMPORARY TABLE scratch (id int);

-- CREATE TABLE commented_out (id int);
/* CREATE TABLE also_commented (id int); */

ALTER TABLE ONLY invoices ADD COLUMN total bigint;

ALTER TABLE IF EXISTS [dbo].[Customers] ADD email text;

CREATE INDEX invoices_customer ON invoices (customer_id);
