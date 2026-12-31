"""Python SDK for the iogrid customer API.

Example::

    import asyncio
    from iogrid import IogridClient

    async def main() -> None:
        async with IogridClient(api_key="iog_...") as iogrid:
            s = await iogrid.request_mobile_session({
                "customer_id": customer_id,
                "region": "auto",
                "client_public_key": public_key,
                "api_key": "iog_...",
            })
            print(s["peer_endpoint"], s["customer_inner_cidr"])

    asyncio.run(main())

This is the one call that works today: the server answers all others with 404.
"""

from __future__ import annotations

from .client import IogridClient
from .errors import IogridError, retry_after_seconds
from .types import (
    ApiKeyMetadata,
    BandwidthRequest,
    CreateApiKeyRequest,
    CreatedApiKey,
    CreateWorkloadRequest,
    DockerRequest,
    ErrorEnvelope,
    GetWorkloadResponse,
    GpuRequest,
    Invoice,
    IosBuildRequest,
    ListApiKeysResponse,
    ListInvoicesResponse,
    ListUsageResponse,
    ListWorkloadsResponse,
    Money,
    QuotaState,
    RequestMobileSessionRequest,
    RequestMobileSessionResponse,
    UsageRecord,
    Workload,
    WorkloadEvent,
    WorkloadResult,
)

__version__ = "0.1.0"

__all__ = [
    "ApiKeyMetadata",
    "BandwidthRequest",
    "CreateApiKeyRequest",
    "CreateWorkloadRequest",
    "CreatedApiKey",
    "DockerRequest",
    "ErrorEnvelope",
    "GetWorkloadResponse",
    "GpuRequest",
    "Invoice",
    "IogridClient",
    "IogridError",
    "IosBuildRequest",
    "ListApiKeysResponse",
    "ListInvoicesResponse",
    "ListUsageResponse",
    "ListWorkloadsResponse",
    "Money",
    "QuotaState",
    "RequestMobileSessionRequest",
    "RequestMobileSessionResponse",
    "UsageRecord",
    "Workload",
    "WorkloadEvent",
    "WorkloadResult",
    "__version__",
    "retry_after_seconds",
]
