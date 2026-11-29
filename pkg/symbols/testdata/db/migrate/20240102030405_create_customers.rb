# SPDX-License-Identifier: Apache-2.0

class CreateCustomers < ActiveRecord::Migration[7.1]
  def change
    create_table :customers
  end
end
