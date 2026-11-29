# SPDX-License-Identifier: Apache-2.0

def upgrade():
    op.execute("CREATE TABLE backfill_state (id int)")


def downgrade():
    pass
