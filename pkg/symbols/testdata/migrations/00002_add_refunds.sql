-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
CREATE TABLE refunds (id uuid PRIMARY KEY, invoice_id uuid NOT NULL);
ALTER TABLE invoices ADD COLUMN refunded boolean NOT NULL DEFAULT false;

-- +goose Down
DROP TABLE refunds;
