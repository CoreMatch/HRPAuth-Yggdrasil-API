# Yggdrasil API WebUI SDK

This SDK package provides the Yggdrasil-related management interfaces for the Armorial WebUI.

## Features

- **Mojang Binding**: Manage Mojang account binding for username-based authentication.
- **Game Profile**: Create game profiles with a random UUID, a custom UUID, or a UUID looked up from a premium Minecraft username.
- **Texture Management**: Direct upload and management of player skins and capes.

## Integration

This package is designed to be aggregated by `HA-WebUI-SDKHandler`. It relies on the host application's core utilities (API request, config, cookies, etc.) via relative imports.

## Routes

The current [manifest](manifest.json) declares schema version 1 and package version 1.1.0. It lists the routes and profile cards mounted into the host WebUI. See the [Armorial Core SDK package guide](https://github.com/CoreMatch/Armorial-Core/blob/main/knowledge/0012-sdk-package-contract.md) for build-time aggregation and the [Armorial Core OpenAPI](https://github.com/CoreMatch/MC-Contract/blob/main/docs/api/openapi/hrpauth-business.yaml) for the package upload and download interface.
