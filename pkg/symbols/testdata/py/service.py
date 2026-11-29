# SPDX-License-Identifier: Apache-2.0
"""Billing service."""

from fastapi import APIRouter, FastAPI
from flask import Blueprint, Flask

__all__ = ["create_invoice", "_exported_private"]
__all__ += ("Ledger",)

app = FastAPI()
router = APIRouter()
flask_app = Flask(__name__)
bp = Blueprint("billing", __name__)


def create_invoice(customer_id: str, amount: int) -> dict:
    """Create an invoice for a customer.

    The amount is in cents.
    """
    return {}


async def send_invoice(invoice_id):
    '''Send an invoice. Retries on failure.'''


def _private_helper():
    pass


def _exported_private():
    pass


class Invoice:
    """A bill."""


class _Hidden:
    pass


@app.get("/invoices/{invoice_id}")
async def get_invoice(invoice_id: str):
    """Fetch one invoice."""
    return {}


@router.post("/invoices")
def post_invoice():
    return {}


@flask_app.route("/refunds", methods=["POST", "PUT"])
def refund():
    """Refund a payment."""


@bp.route("/health")
def health():
    return "ok"


def create_app():
    inner = Flask(__name__)

    @inner.route("/inner/<int:id>", methods=("DELETE",))
    def inner_route(id):
        return ""

    return inner
