#!/usr/bin/env python3
# pylint: disable=invalid-name,too-many-branches
# ruff: noqa: TRY003,EM102,PLR2004,FURB162
"""Reject unproven or tampered SMSv2 release capability assets."""

import datetime as dt
import hashlib
import json
import pathlib
import re
import sys
from typing import NoReturn

CONTRACT_ID = "f5xc-smsv2-api/v1"
SUPPORTED_CONTRACT_VERSIONS = {"7.0.0", "7.3.0"}
# Reviewed additions from immutable API-spec release v12.5.2. This canonical
# projection binds endpoint mappings, identity joins, evidence references, and
# every explicit qualification hold independently of the release label.
# Reviewable input: tests/fixtures/smsv2-contract-7.3-extensions.json.
CONTRACT_73_EXTENSION_SHA256 = (
    "3f28bebbc52ae40b1ab5b1e6b44f6473883f10fa8a73c5d14b2ae154c0782d1a"
)
TELEMETRY_SCHEMA_ID = "f5xc-smsv2-aws-tgw-telemetry/v2"
REQUIRED_FACTS = {
    "runtime",
    "gre",
    "bgp",
    "mtu",
    "route",
    "bgp_inside_cidr_block",
}
BASE_CAPABILITIES = {
    "aws_ce_create": "available",
    "runtime_status": "available",
    "tgw_connect": "available",
}
NODE_CONFIGURATION_CAPABILITIES = {
    **BASE_CAPABILITIES,
    "aws_node_configuration": "available",
}
UPGRADE_CAPABILITIES = {**BASE_CAPABILITIES, "site_upgrade": "available"}
UPGRADE_NODE_CONFIGURATION_CAPABILITIES = {
    **UPGRADE_CAPABILITIES,
    "aws_node_configuration": "available",
}
BASE_UNAVAILABLE_CAPABILITIES = {
    "aws_ce_create": "unavailable",
    "runtime_status": "unavailable",
    "tgw_connect": "unavailable",
}
NODE_CONFIGURATION_UNAVAILABLE_CAPABILITIES = {
    **BASE_UNAVAILABLE_CAPABILITIES,
    "aws_node_configuration": "unavailable",
}
UPGRADE_UNAVAILABLE_CAPABILITIES = {
    **BASE_UNAVAILABLE_CAPABILITIES,
    "site_upgrade": "unavailable",
}
UPGRADE_NODE_CONFIGURATION_UNAVAILABLE_CAPABILITIES = {
    **UPGRADE_UNAVAILABLE_CAPABILITIES,
    "aws_node_configuration": "unavailable",
}
BLOCKING_CONDITIONS = [
    "mac_only_interface_rejected_by_live_api",
    "public_ip_empty_string_null_round_trip",
]
BASE_AUTHORITIES = {
    "f5xc": [
        "smsv2_configuration",
        "runtime_health",
        "bgp_peers",
        "bgp_routes",
        "simplified_routes",
    ],
    "aws": [
        "eni",
        "transit_gateway",
        "transit_gateway_connect",
        "gre_endpoints",
        "bgp_inside_cidrs",
        "autonomous_system_numbers",
    ],
}
UPGRADE_AUTHORITIES = {
    **BASE_AUTHORITIES,
    "f5xc": [*BASE_AUTHORITIES["f5xc"], "site_upgrade_observation"],
}
RUNTIME_ENDPOINTS = {
    "configuration": {
        "method": "GET",
        "path": "/api/config/namespaces/{namespace}/securemesh_site_v2s/{site}",
        "operation_id": "ves.io.schema.views.securemesh_site_v2.API.Get",
        "response_schema": "securemesh_site_v2GetResponse",
        "authority": "f5xc",
        "semantics": "configuration",
    },
    "health": {
        "method": "GET",
        "path": "/api/operate/namespaces/system/sites/{site}/vpm/debug/global/health",
        "operation_id": "ves.io.schema.operate.debug.CustomPublicAPI.HealthPublic",
        "response_schema": "debugHealthResponse",
        "authority": "f5xc",
        "semantics": "observational_read_only",
    },
    "bgp_peers": {
        "method": "GET",
        "path": "/api/operate/namespaces/{namespace}/sites/{site}/ver/bgp_peers",
        "operation_id": "ves.io.schema.operate.bgp.CustomPublicAPI.ShowBGPPeers",
        "response_schema": "bgpBGPPeersResponse",
        "authority": "f5xc",
        "semantics": "observational_read_only",
    },
    "bgp_routes": {
        "method": "GET",
        "path": "/api/operate/namespaces/{namespace}/sites/{site}/ver/bgp_routes",
        "operation_id": "ves.io.schema.operate.bgp.CustomPublicAPI.ShowBGPRoutes",
        "response_schema": "bgpBGPRoutesResponse",
        "authority": "f5xc",
        "semantics": "observational_read_only",
    },
    "simplified_routes": {
        "method": "POST",
        "path": "/api/operate/namespaces/{namespace}/sites/{site}/ver/simplified_routes",
        "operation_id": "ves.io.schema.operate.route.CustomPublicAPI.ShowSimplifiedRoutes",
        "request_schema": "routeSimplifiedRouteRequest",
        "response_schema": "routeSimplifiedRouteResponse",
        "authority": "f5xc",
        "semantics": "observational_read_only",
    },
}
SITE_UPGRADE_OPERATIONS = {
    "site_status": {
        "method": "GET",
        "path": "/api/config/namespaces/{namespace}/sites/{site}",
        "operation_id": "ves.io.schema.site.API.Get",
        "response_schema": "siteGetResponse",
        "response_mappings": {
            "software_installed_version": "status[].volterra_software_status.last_installed_version",
            "software_available_version": "status[].volterra_software_status.available_version",
            "software_deployment_phase": "status[].volterra_software_status.deployment_state.phase",
            "software_deployment_result": "status[].volterra_software_status.deployment_state.result",
            "os_installed_version": "status[].operating_system_status.deployment_state.version",
            "os_available_version": "status[].operating_system_status.available_version",
            "os_deployment_phase": "status[].operating_system_status.deployment_state.phase",
            "os_deployment_result": "status[].operating_system_status.deployment_state.result",
            "site_state": "spec.site_state",
        },
    },
    "target_discovery": {
        "method": "GET",
        "path": "/api/maurice/upgradable_sw_versions",
        "operation_id": "ves.io.schema.upgrade_status.UpgradeStatusCustomApi.GetUpgradableSWVersions",
        "response_schema": "upgrade_statusGetUpgradableSWVersionsResponse",
        "query_mappings": {
            "installed_os_version": "current_os_version",
            "installed_software_version": "current_sw_version",
        },
        "response_mappings": {"upgradable_software_versions": "sw_versions[]"},
    },
    "precheck": {
        "method": "GET",
        "path": "/api/maurice/namespaces/{namespace}/sites/{site}/pre_upgrade_check",
        "operation_id": "ves.io.schema.upgrade_status.UpgradeStatusCustomApi.PreUpgradeCheck",
        "response_schema": "upgrade_statusPreUpgradeCheckResponse",
        "query_mappings": {"software_version": "sw_version"},
        "response_mappings": {
            "checks": "checklist[]",
            "name": "checklist[].item",
            "status": "checklist[].status",
        },
        "passing_statuses": ["CHECKLIST_PASSED", "CHECKLIST_WARNING"],
        "failure_statuses": ["CHECKLIST_FAILED", "CHECKLIST_UNKNOWN"],
    },
    "upgrade_status": {
        "method": "GET",
        "path": "/api/maurice/namespaces/{namespace}/sites/{site}/upgrade_status",
        "operation_id": "ves.io.schema.upgrade_status.UpgradeStatusCustomApi.GetUpgradeStatus",
        "response_schema": "upgrade_statusGetUpgradeStatusResponse",
        "response_mappings": {
            "version": "upgrade_status.sw_upgrade_progress.version",
            "status": "upgrade_status.sw_upgrade_progress.status",
            "site_level_status": "upgrade_status.sw_upgrade_progress.site_level_upgrade.status",
            "node_level_status": "upgrade_status.sw_upgrade_progress.node_level_upgrade.status",
            "validation_status": "upgrade_status.sw_upgrade_progress.validation.status",
            "os_setup_status": "upgrade_status.sw_upgrade_progress.os_setup.status",
        },
    },
    "software_upgrade": {
        "method": "POST",
        "path": "/api/config/namespaces/{namespace}/sites/{site}/upgrade_sw",
        "operation_id": "ves.io.schema.site.UpgradeAPI.UpgradeSW",
        "request_schema": "siteUpgradeSWRequest",
        "request_mappings": {
            "site": "name",
            "software_version": "version",
            "force": "force",
        },
        "force": False,
        "semantics": "asynchronous",
    },
    "os_upgrade": {
        "method": "POST",
        "path": "/api/config/namespaces/{namespace}/sites/{site}/upgrade_os",
        "operation_id": "ves.io.schema.site.UpgradeAPI.UpgradeOS",
        "request_schema": "siteUpgradeOSRequest",
        "request_mappings": {
            "site": "name",
            "os_version": "version",
            "force": "force",
        },
        "force": False,
        "semantics": "asynchronous",
    },
}
SITE_UPGRADE_SEMANTICS = {
    "eligibility": {
        "site_state": "ONLINE",
        "os_target": "equals_advertised_os_available_version",
        "software_target": "listed_in_upgradable_software_versions",
        "software_prechecks": "all_pass_or_warning",
    },
    "polling": {
        "transient_failure_values": ["UPGRADE_FAILED", "FAILED"],
        "failure_semantics": "transient_until_bounded_timeout",
        "completion": "supplied_targets_installed_and_site_online",
        "timeout_authority": "caller",
    },
    "redaction": {
        "exported": "sanitized_status_fields_only",
        "prohibited": ["raw_api_messages", "node_identifiers", "urls"],
    },
}
SITE_UPGRADE_EVIDENCE_FACTS = {
    "installed_and_available_versions",
    "deployment_phase_and_result",
    "site_state",
    "software_target_advertised",
    "software_prechecks_passed",
    "transient_failure_observed",
}


def fail(message: str) -> NoReturn:
    """Exit with a release-validation failure."""
    raise SystemExit(f"SMSv2 release validation failed: {message}")


def load_json(path: pathlib.Path, description: str) -> dict:
    """Load a required JSON object or fail with its asset description."""
    try:
        value = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError) as error:
        fail(f"malformed {description}: {error}")
    if not isinstance(value, dict):
        fail(f"malformed {description}: expected an object")
    return value


def version_at_least(version: object, minimum: tuple[int, int]) -> bool:
    """Return whether a dotted contract version meets the required major/minor."""
    if not isinstance(version, str):
        return False
    parts = version.split(".")
    if len(parts) != 3 or not all(part.isdigit() for part in parts):
        return False
    return tuple(int(part) for part in parts[:2]) >= minimum


def validate_site_upgrade(site_upgrade: object, contract_version: object) -> None:
    """Validate exact upgrade operations and fail-closed observation semantics."""
    if not isinstance(site_upgrade, dict) or not version_at_least(
        contract_version, (6, 1)
    ):
        fail("site upgrade requires a v6.1-or-newer contract")
    expected_keys = {
        *SITE_UPGRADE_OPERATIONS,
        *SITE_UPGRADE_SEMANTICS,
        "verified_path",
    }
    if set(site_upgrade) != expected_keys:
        fail("site upgrade operation inventory is incomplete")
    for name, expected in SITE_UPGRADE_OPERATIONS.items():
        if site_upgrade.get(name) != expected:
            fail(f"site upgrade operation {name} is incomplete or legacy")
    for name, expected in SITE_UPGRADE_SEMANTICS.items():
        if site_upgrade.get(name) != expected:
            fail(f"site upgrade {name} contract is incomplete")
    verified_path = site_upgrade.get("verified_path")
    if not isinstance(verified_path, dict) or set(verified_path) != {
        "installed_os",
        "installed_software",
        "software_prechecks",
        "target_os",
        "target_software",
    }:
        fail("site upgrade verified path is incomplete")
    if verified_path.get("software_prechecks") != "passed" or not all(
        isinstance(value, str) and value
        for key, value in verified_path.items()
        if key != "software_prechecks"
    ):
        fail("site upgrade verified path is not evidence-backed")


def validate_manifest(directory: pathlib.Path, tag: str, commit: str) -> dict:
    """Validate the manifest identity, asset set, and checksums."""
    manifest = load_json(directory / "smsv2-contract-manifest.json", "manifest")
    if set(manifest) != {
        "assets",
        "contract_id",
        "contract_version",
        "release",
        "schema_version",
    }:
        fail("manifest fields are malformed")
    if (
        manifest["schema_version"] != 1
        or manifest["contract_id"] != CONTRACT_ID
        or manifest["contract_version"] not in SUPPORTED_CONTRACT_VERSIONS
    ):
        fail("manifest contract identity is unsupported")
    if manifest["release"] != {"tag": tag, "commit": commit}:
        fail("manifest release identity does not match the resolved tag")
    required = {"smsv2-contract.json", "smsv2-evidence-receipt.json"}
    if set(manifest["assets"]) != required:
        fail("manifest asset set is incomplete")
    for name in required:
        expected = manifest["assets"][name]
        actual = "sha256:" + hashlib.sha256((directory / name).read_bytes()).hexdigest()
        if expected != actual:
            fail(f"manifest checksum mismatch for {name}")
    return manifest


def valid_source(value: object, *, schema_paths: list[str], asset_path: str) -> bool:
    """Return whether a capability source is immutable and schema-specific."""
    if not isinstance(value, dict):
        return False
    return (
        set(value)
        == {"repository", "commit", "asset_path", "asset_sha256", "schema_paths"}
        and value.get("repository") == "f5-sales-demo/api-specs-enriched"
        and value.get("asset_path") == asset_path
        and isinstance(value.get("commit"), str)
        and re.fullmatch(r"[0-9a-f]{40}", value["commit"]) is not None
        and valid_typed_sha256(value.get("asset_sha256"))
        and value.get("schema_paths") == schema_paths
    )


def validate_azure_contract(azure: object) -> None:
    """Validate the fail-closed Azure multihop and response-only BGP boundary."""
    if not isinstance(azure, dict) or azure.get("availability") != "evidence_backed":
        fail("Azure SMSv2 availability is unsupported")
    boundary = azure.get("route_server_ebgp_multihop")
    if not isinstance(boundary, dict) or set(boundary) != {
        "availability",
        "enforcement",
        "reason",
        "source",
        "future_mapping_requirements",
    }:
        fail("Azure Route Server eBGP multihop boundary is incomplete")
    if (
        boundary.get("availability") != "unavailable"
        or boundary.get("enforcement") != "reject_before_mutation"
        or boundary.get("reason") != "no_schema_valid_ebgp_multihop_request_control"
        or boundary.get("future_mapping_requirements")
        != {
            "request_schema_path": "explicit",
            "request_field_path": "explicit",
            "request_value_semantics": "explicit",
            "schema_validation": "required",
            "runtime_acceptance": "required",
        }
        or not valid_source(
            boundary.get("source"),
            asset_path="docs/specifications/api/network.json",
            schema_paths=[
                "components.schemas.bgpPeer",
                "components.schemas.bgpPeerExternal",
                "components.schemas.bgpBgpParameters",
            ],
        )
    ):
        fail("Azure Route Server eBGP multihop boundary is not fail-closed")
    runtime = azure.get("runtime")
    bgp = runtime.get("bgp_configuration") if isinstance(runtime, dict) else None
    if not isinstance(bgp, dict) or "request_mappings" in bgp:
        fail("Azure BGP response-only observation was promoted to a request input")
    expected_observation = {
        "method": "GET",
        "path": "/api/config/namespaces/{namespace}/bgps/{name}",
        "operation_id": "ves.io.schema.bgp.API.Get",
        "response_schema": "bgpGetResponse",
        "authority": "f5xc",
        "semantics": "observational_read_only",
        "request_eligibility": "rejected_without_authoritative_request_schema",
        "response_mappings": {
            "parameters": "spec.bgp_parameters",
            "peers": "spec.peers[]",
            "target_service": "spec.peers[].target_service",
            "family_inet_v6": "spec.peers[].external.family_inet_v6",
        },
        "response_only_fields": [
            "spec.peers[].target_service",
            "spec.peers[].external.family_inet_v6",
        ],
    }
    observed_observation = {key: bgp.get(key) for key in expected_observation}
    if observed_observation != expected_observation:
        fail("Azure BGP response-only observation contract is incomplete")
    source = bgp.get("source")
    if not valid_source(
        source,
        asset_path="docs/specifications/api/network.json",
        schema_paths=[
            "components.schemas.bgpPeer",
            "components.schemas.bgpPeerExternal",
            "components.schemas.bgpBgpParameters",
            "components.schemas.bgpGetResponse",
        ],
    ):
        fail("Azure BGP response-only observation provenance is incomplete")
    evidence = bgp.get("evidence_receipt")
    live = bgp.get("live_evidence")
    if not isinstance(evidence, dict) or not isinstance(live, dict):
        fail("Azure BGP response-only evidence is incomplete")
    if evidence.get(
        "path"
    ) != "config/evidence/azure_bgp_response_drift_v7.0.0.json" or not valid_sha256_hex(
        evidence.get("sha256")
    ):
        fail("Azure BGP response-only evidence is incomplete")
    expected_live_evidence = {
        "method": "GET",
        "sanitized": True,
        "form_metadata": {"create_form": None, "replace_form": None},
    }
    observed_live_evidence = {key: live.get(key) for key in expected_live_evidence}
    if observed_live_evidence != expected_live_evidence:
        fail("Azure BGP response-only evidence is incomplete")


def validate_reviewed_extensions(contract: dict, contract_version: str) -> None:
    """Bind additive observations to reviewed content without promoting holds."""
    providers = contract.get("providers", {})
    aws = providers.get("aws", {})
    azure = providers.get("azure", {})
    projection = {
        "aws_physical_interfaces": aws.get("runtime", {}).get("physical_interfaces"),
        "azure_health": azure.get("runtime", {}).get("health"),
        "azure_slo_bgp_relay": azure.get("slo_bgp_relay"),
    }
    if contract_version == "7.0.0":
        if any(value is not None for value in projection.values()):
            fail("contract additions require their reviewed version")
        return
    canonical = json.dumps(
        projection, sort_keys=True, separators=(",", ":"), ensure_ascii=True
    ).encode()
    if hashlib.sha256(canonical).hexdigest() != CONTRACT_73_EXTENSION_SHA256:
        fail("contract additions differ from reviewed mappings and qualification holds")


def validate_contract(contract: dict, contract_id: str, contract_version: str) -> None:
    """Validate the exact SMSv2 runtime, authority, and fail-closed capability contract."""
    aws = contract.get("providers", {}).get("aws", {})
    if (
        contract.get("contract_id") != contract_id
        or contract.get("version") != contract_version
        or contract_version not in SUPPORTED_CONTRACT_VERSIONS
        or contract.get("resource") != "securemesh_site_v2"
    ):
        fail("SMSv2 contract identity is invalid")
    validate_reviewed_extensions(contract, contract_version)
    api = contract.get("api", {})
    if api.get("namespace") != "system" or set(api.get("operations", [])) != {
        "create",
        "read",
        "replace",
        "delete",
    }:
        fail("system-namespace CRUD declaration is incomplete")
    if (
        aws.get("node_list_path") != "aws.not_managed.node_list[]"
        or aws.get("interface_list_path")
        != "aws.not_managed.node_list[].interface_list[]"
    ):
        fail("AWS SMSv2 configuration paths are unsupported")
    if aws.get("interface_identity") != {
        "fields": ["node", "ethernet_interface.mac"],
        "guest_device": "rejected",
        "known_value_policy": "reject_null_incomplete_malformed_ambiguous_or_inconsistent",
        "mac": {
            "configuration_path": "spec.aws.not_managed.node_list[].interface_list[].ethernet_interface.mac",
            "input_field": "mac",
            "normalization": "ieee802_lowercase_colon",
            "nullable": False,
        },
        "node": {
            "configuration_path": "spec.aws.not_managed.node_list[].hostname",
            "input_field": "node",
            "normalization": "trim",
            "nullable": False,
        },
        "uniqueness_scope": "node",
        "unknown_value_policy": "defer",
    }:
        fail("AWS interface identity must be MAC-bound")
    if aws.get("roles") != [
        {"name": "slo", "network_option": "site_local_network"},
        {"name": "sli", "network_option": "site_local_inside_network"},
    ]:
        fail("AWS interface role declarations are incomplete")
    intake = aws.get("telemetry_intake", {})
    if (
        intake.get("schema_id") != TELEMETRY_SCHEMA_ID
        or intake.get("unavailable_facts") != []
        or set(intake.get("required_facts", [])) != REQUIRED_FACTS
        or set(intake.get("observed_facts", [])) != REQUIRED_FACTS
    ):
        fail("AWS telemetry declaration is incomplete")
    runtime = aws.get("runtime", {})
    expected_runtime = set(RUNTIME_ENDPOINTS)
    if contract_version == "7.3.0":
        expected_runtime.add("physical_interfaces")
    if set(runtime) != expected_runtime:
        fail("F5 runtime endpoint inventory is incomplete")
    for name, expected in RUNTIME_ENDPOINTS.items():
        actual = runtime.get(name, {})
        if any(actual.get(key) != value for key, value in expected.items()):
            fail(f"F5 runtime endpoint {name} is incomplete or legacy")
        mappings = actual.get("response_mappings")
        if not isinstance(mappings, dict) or not mappings:
            fail(f"F5 runtime endpoint {name} has no response mappings")
    if runtime["configuration"].get("correlation") != ["node", "normalized_mac"]:
        fail("configuration correlation must use node and normalized MAC")
    if (
        runtime["bgp_peers"].get("response_mappings", {}).get("state_changed_at")
        != "ver[].peer[].up_down_timestamp"
    ):
        fail("BGP state timestamp mapping is incomplete")
    if "observed_at" in runtime["bgp_peers"].get("response_mappings", {}):
        fail("BGP observation freshness is unsupported")
    if runtime["simplified_routes"].get("request_mappings") != {
        "node_scope": "all_nodes",
        "roles": ["slo", "sli"],
    }:
        fail("simplified route request mapping is incomplete")
    site_upgrade = aws.get("site_upgrade")
    has_site_upgrade = site_upgrade is not None
    if has_site_upgrade:
        validate_site_upgrade(site_upgrade, contract_version)
    has_node_configuration = aws.get("node_configuration") is not None
    expected_authorities = UPGRADE_AUTHORITIES if has_site_upgrade else BASE_AUTHORITIES
    if aws.get("authorities") != expected_authorities:
        fail("F5 and AWS authority declarations do not match the v3 contract")
    if aws.get("prohibited_legacy_apis") != ["aws_vpc_site", "aws_tgw_site"]:
        fail("legacy AWS site APIs must remain prohibited")
    availability = aws.get("availability")
    available_capabilities = (
        UPGRADE_NODE_CONFIGURATION_CAPABILITIES
        if has_site_upgrade and has_node_configuration
        else UPGRADE_CAPABILITIES
        if has_site_upgrade
        else NODE_CONFIGURATION_CAPABILITIES
        if has_node_configuration
        else BASE_CAPABILITIES
    )
    unavailable_capabilities = (
        UPGRADE_NODE_CONFIGURATION_UNAVAILABLE_CAPABILITIES
        if has_site_upgrade and has_node_configuration
        else UPGRADE_UNAVAILABLE_CAPABILITIES
        if has_site_upgrade
        else NODE_CONFIGURATION_UNAVAILABLE_CAPABILITIES
        if has_node_configuration
        else BASE_UNAVAILABLE_CAPABILITIES
    )
    if availability == "evidence_backed":
        if (
            aws.get("capabilities") != available_capabilities
            or aws.get("unavailable_capabilities") != []
            or intake.get("availability") != "available"
            or intake.get("complete") is not True
        ):
            fail("evidence-backed AWS capabilities and telemetry are incoherent")
    elif availability == "schema_only":
        if (
            aws.get("capabilities") != unavailable_capabilities
            or set(aws.get("unavailable_capabilities", []))
            != set(unavailable_capabilities)
            or intake.get("availability") != "unavailable"
            or intake.get("complete") is not False
        ):
            fail("schema-only AWS capabilities and telemetry must fail closed")
    else:
        fail("AWS contract availability is unsupported")
    validate_azure_contract(contract.get("providers", {}).get("azure"))


def validate_openapi(openapi: dict) -> None:
    """Require the SMSv2 node wire schema used by the fail-closed evidence."""
    public_ip = (
        openapi.get("components", {})
        .get("schemas", {})
        .get("viewssecuremesh_site_v2Node", {})
        .get("properties", {})
        .get("public_ip")
    )
    if not isinstance(public_ip, dict) or public_ip.get("type") != "string":
        fail("SMSv2 node public_ip schema is missing or malformed")
    if public_ip.get("nullable") is not True:
        fail("SMSv2 node public_ip must preserve the null wire value")


def release_qualification_time(
    directory: pathlib.Path,
    metadata_path: pathlib.Path,
    tag: str,
    commit: str,
) -> dt.datetime:
    """Bind historical qualification to the same immutable published assets."""
    metadata = load_json(metadata_path, "GitHub release metadata")
    if (
        metadata.get("tag_name") != tag
        or metadata.get("draft") is not False
        or metadata.get("prerelease") is not False
        or metadata.get("immutable") is not True
        or metadata.get("html_url")
        != f"https://github.com/f5-sales-demo/api-specs-enriched/releases/tag/{tag}"
    ):
        fail("qualification context must be the exact final immutable release")
    body = metadata.get("body")
    matches = (
        re.findall(r"^<!-- publication-receipt:(.*) -->$", body, re.MULTILINE)
        if isinstance(body, str)
        else []
    )
    if len(matches) != 1:
        fail("qualification context requires exactly one publication receipt")
    try:
        receipt = json.loads(matches[0])
    except (ValueError, TypeError):
        fail("qualification publication receipt is malformed")
    if (
        not isinstance(receipt, dict)
        or set(receipt) != {"assets", "commit", "version"}
        or receipt.get("version") != tag.removeprefix("v")
        or receipt.get("commit") != commit
        or not isinstance(receipt.get("assets"), dict)
    ):
        fail("qualification publication receipt names another source")
    assets = metadata.get("assets")
    if not isinstance(assets, list) or not all(
        isinstance(asset, dict) for asset in assets
    ):
        fail("qualification release asset inventory is malformed")
    for name in (
        "smsv2-contract-manifest.json",
        "smsv2-contract.json",
        "smsv2-evidence-receipt.json",
    ):
        digest = "sha256:" + hashlib.sha256((directory / name).read_bytes()).hexdigest()
        matching = [asset for asset in assets if asset.get("name") == name]
        if (
            len(matching) != 1
            or matching[0].get("digest") != digest
            or receipt["assets"].get(name) != digest
        ):
            fail(f"qualification publication checksum mismatch for {name}")
    try:
        published_at = dt.datetime.fromisoformat(
            metadata["published_at"].replace("Z", "+00:00")
        )
        if published_at.tzinfo is None or published_at.utcoffset() is None:
            fail("release publication timestamp must include a timezone")
    except (KeyError, AttributeError, ValueError):
        fail("release publication timestamp is invalid")
    utc = dt.timezone.utc  # noqa: UP017 -- Python 3.9 compatibility is required.
    if published_at > dt.datetime.now(utc):
        fail("release publication timestamp is in the future")
    return published_at


def validate_evidence(
    evidence: dict,
    contract_id: str,
    availability: str,
    site_upgrade: object,
    *,
    qualification_time: object = None,
) -> None:
    """Validate the age and sanitization of the behavioral evidence."""
    try:
        observed_at = dt.datetime.fromisoformat(
            evidence["recorded_at"].replace("Z", "+00:00")
        )
        if observed_at.tzinfo is None or observed_at.utcoffset() is None:
            fail("evidence observation timestamp must include a timezone")
    except (KeyError, AttributeError, ValueError):
        fail("evidence observation timestamp is invalid")
    utc = dt.timezone.utc  # noqa: UP017 -- Python 3.9 compatibility is required.
    reference = dt.datetime.now(utc)
    if qualification_time is not None:
        if (
            not isinstance(qualification_time, dt.datetime)
            or qualification_time.tzinfo is None
            or qualification_time.utcoffset() is None
            or qualification_time > reference
        ):
            fail("evidence qualification time is invalid")
        reference = qualification_time
        if observed_at > reference:
            fail("evidence postdates release publication")
    if reference - observed_at > dt.timedelta(days=90):
        fail("evidence is stale")
    receipts = evidence.get("receipts")
    if (
        evidence.get("contract_id") != contract_id
        or not isinstance(receipts, list)
        or not receipts
    ):
        fail("evidence receipt is malformed")
    if not all(
        item.get("sanitized") is True and item.get("redaction") for item in receipts
    ):
        fail("evidence receipt is not sanitized")
    if isinstance(site_upgrade, dict) and availability == "evidence_backed":
        upgrade_receipts = [
            item
            for item in receipts
            if item.get("operations")
            == [
                "site_status",
                "target_discovery",
                "precheck",
                "software_upgrade",
                "os_upgrade",
            ]
        ]
        if len(upgrade_receipts) != 1:
            fail("site upgrade evidence receipt is missing or ambiguous")
        receipt = upgrade_receipts[0]
        if (
            receipt.get("result") != "accepted"
            or receipt.get("upgrade_path") != site_upgrade.get("verified_path")
            or set(receipt.get("validated_facts", [])) != SITE_UPGRADE_EVIDENCE_FACTS
        ):
            fail("site upgrade evidence does not match the contract")
    if availability == "schema_only":
        if len(receipts) != 1:
            fail("schema-only evidence must contain one blocking receipt")
        receipt = receipts[0]
        if (
            receipt.get("operations") != ["replace"]
            or receipt.get("result") != "rejected"
            or receipt.get("blocking_conditions") != BLOCKING_CONDITIONS
        ):
            fail("schema-only evidence does not match the live API blockers")


def validate_concurrency(concurrency: dict, version: str) -> None:
    """Validate complete provider-wide concurrency coverage or exclusion."""
    resources = concurrency.get("resources")
    exclusions = concurrency.get("exclusions")
    if not isinstance(resources, list) or not isinstance(exclusions, list):
        fail("provider-wide concurrency inventory is incomplete")
    counts_match = all(
        concurrency.get(key) == len(resources)
        for key in ("eligible_count", "covered_count")
    )
    exclusions_match = concurrency.get("excluded_count") == len(exclusions)
    if (
        concurrency.get("version") != version
        or not counts_match
        or not exclusions_match
    ):
        fail("provider-wide concurrency inventory is incomplete")
    if not all(
        item.get("token") == "resource_version"
        and item.get("get", {}).get("schema")
        and item.get("replace", {}).get("schema")
        for item in resources
    ):
        fail("provider-wide concurrency inventory contains an invalid resource")
    if not all(item.get("api_identity") and item.get("reason") for item in exclusions):
        fail("concurrency exclusion lacks evidence-backed identity and reason")


def valid_parity_paths(paths: object) -> tuple[list[str], bool]:
    """Return named parity paths and whether the path collection is valid."""
    if not isinstance(paths, list):
        return [], False
    path_names = []
    for item in paths:
        if not isinstance(item, dict):
            return [], False
        path = item.get("path")
        if not isinstance(path, str) or not path:
            return [], False
        path_names.append(path)
    return path_names, True


def valid_typed_sha256(value: object) -> bool:
    """Return whether value is a canonical typed SHA-256 digest."""
    return (
        isinstance(value, str)
        and re.fullmatch(r"sha256:[0-9a-f]{64}", value) is not None
    )


def valid_sha256_hex(value: object) -> bool:
    """Return whether value is the contract's bare lowercase SHA-256 form."""
    return isinstance(value, str) and re.fullmatch(r"[0-9a-f]{64}", value) is not None


def valid_observed_date(value: object) -> bool:
    """Return whether value is a concrete ISO calendar date."""
    if not isinstance(value, str):
        return False
    try:
        dt.date.fromisoformat(value)
    except ValueError:
        return False
    return True


def removal_path_is_absent(path: str, path_names: list[str]) -> bool:
    """Return whether a removed field and all descendants are absent."""
    return not any(
        candidate == path or candidate.startswith(path + ".")
        for candidate in path_names
    )


def validate_platform_removal_evidence(parity: dict, path_names: list[str]) -> bool:
    """Validate the exact evidence-backed rSeries platform removal."""
    removals = parity.get("current_platform_removals")
    evidence = parity.get("platform_removal_evidence")
    path = "spec.rseries"
    if removals != [path] or not isinstance(evidence, dict) or set(evidence) != {path}:
        return False
    proof = evidence[path]
    if not isinstance(proof, dict):
        return False
    return all(
        (
            proof.get("classification") == "current_platform_removal",
            proof.get("proof_kind") == "explicit_api_rejection",
            proof.get("http_status") in (400, 410, 422),
            isinstance(proof.get("server_message"), str)
            and proof["server_message"].strip().casefold()
            == "Rseries provider is not supported for SecureMeshSite".casefold(),
            valid_observed_date(proof.get("observed_date")),
            valid_typed_sha256(proof.get("legacy_fixture_sha256")),
            valid_typed_sha256(proof.get("probe_receipt_sha256")),
            removal_path_is_absent(path, path_names),
        )
    )


def validate_feature_contract(
    parity: dict, path_names: list[str], version: str
) -> bool:
    """Validate the versioned private ADN and EKS contract."""
    removals = parity.get("verified_removals")
    evidence = parity.get("verified_removal_evidence")
    path = "spec.private_adn"
    major = int(version.split(".", maxsplit=1)[0])
    if major >= 9:
        return (
            removals == []
            and evidence == {}
            and path in path_names
            and "spec.eks_k8s" in path_names
        )
    if removals != [path] or not isinstance(evidence, dict) or set(evidence) != {path}:
        return False
    proof = evidence[path]
    if not isinstance(proof, dict):
        return False
    return all(
        (
            proof.get("classification") == "current_feature_removal",
            proof.get("proof_kind") == "create_read_normalization",
            proof.get("create_status") == 200,
            proof.get("get_status") == 200,
            proof.get("server_behavior") == "silently_removed",
            proof.get("absence_after_probe_verified") is True,
            valid_observed_date(proof.get("observed_date")),
            valid_typed_sha256(proof.get("legacy_fixture_sha256")),
            valid_typed_sha256(proof.get("probe_receipt_sha256")),
            removal_path_is_absent(path, path_names),
        )
    )


def validate_parity(parity: dict, version: str) -> None:
    """Validate the exhaustive SMSv2 path classifications."""
    paths = parity.get("paths")
    path_names, paths_are_valid = valid_parity_paths(paths)
    choice_groups = parity.get("choice_groups")
    identity_is_valid = (
        parity.get("version") == version
        and parity.get("resource") == "securemesh_site_v2"
        and parity.get("root_schema") == "securemesh_site_v2CreateRequest"
    )
    path_inventory_is_valid = (
        paths_are_valid
        and len(set(path_names)) == len(path_names)
        and parity.get("path_count") == len(path_names)
        and isinstance(choice_groups, dict)
        and all(
            isinstance(group, str)
            and group
            and isinstance(members, list)
            and members
            and len(set(members)) == len(members)
            and all(isinstance(member, str) and member for member in members)
            for group, members in choice_groups.items()
        )
    )
    classifications_are_valid = parity.get("deprecated_exclusions") == []
    segment_contract_is_valid = "spec.segment_vrf[].segment_network" in path_names
    removal_evidence_is_valid = validate_platform_removal_evidence(
        parity, path_names
    ) and validate_feature_contract(parity, path_names, version)
    if not all(
        (
            identity_is_valid,
            path_inventory_is_valid,
            classifications_are_valid,
            segment_contract_is_valid,
            removal_evidence_is_valid,
        )
    ):
        fail("SMSv2 nested parity manifest is incomplete")


def main() -> None:
    """Validate all release assets supplied on the command line."""
    if len(sys.argv) not in (4, 6) or (
        len(sys.argv) == 6 and sys.argv[4] != "--release-metadata"
    ):
        fail(
            "usage: validate-smsv2-release.py ASSET_DIRECTORY RELEASE_TAG COMMIT "
            "[--release-metadata VERIFIED_RELEASE_METADATA]"
        )
    directory = pathlib.Path(sys.argv[1])
    tag, commit = sys.argv[2:4]
    manifest = validate_manifest(directory, tag, commit)
    qualification_time = (
        release_qualification_time(directory, pathlib.Path(sys.argv[5]), tag, commit)
        if len(sys.argv) == 6
        else None
    )
    contract = load_json(directory / "smsv2-contract.json", "SMSv2 contract")
    evidence = load_json(directory / "smsv2-evidence-receipt.json", "SMSv2 evidence")
    openapi = load_json(directory / "openapi.json", "OpenAPI specification")
    concurrency = load_json(
        directory / "concurrency_contracts.json", "concurrency inventory"
    )
    parity = load_json(
        directory / "smsv2_parity_manifest.json", "SMSv2 parity manifest"
    )
    contract_id = manifest["contract_id"]
    version = tag.removeprefix("v")
    validate_contract(contract, contract_id, manifest["contract_version"])
    validate_openapi(openapi)
    validate_evidence(
        evidence,
        contract_id,
        contract["providers"]["aws"]["availability"],
        contract["providers"]["aws"].get("site_upgrade"),
        qualification_time=qualification_time,
    )
    validate_concurrency(concurrency, version)
    validate_parity(parity, version)
    if qualification_time is not None:
        print(
            f"SMSv2 evidence qualified at immutable publication {qualification_time.isoformat()}"
        )


if __name__ == "__main__":
    main()
