# Security

## Send a report of a vulnerability

Do not write about a vulnerability in a public location, for example in a pull request.

Send a private report on GitHub:

1. Get a GitHub account. It is necessary for the report.
2. Open <https://github.com/kljama/dinis/security/advisories/new>.

Only you and the maintainer of DINIS can read the report.

Write these items in the report:

- The version of DINIS (`dinis -version`, or the first lines of the log), and the method that you used to install it
- The steps that show the problem
- The actions that an attacker can do with it.

Do not send tokens, passwords, or the data of your network.

## Versions with corrections

Only the newest version gets corrections. [CHANGELOG.md](CHANGELOG.md) has the changes of each version.

## Known limits

The default settings are for a safe test network. For example, without `DINIS_API_TOKEN`, DINIS has no authentication.

For other networks, refer to these texts:

- The [security manual](docs/security.md)
- The section [Reverse proxy](docs/installation.md#reverse-proxy) of the installation manual.

They give the settings for other networks, and the limits of these settings (for example, of the presets `docker` and `private`). A default or a limit is not a vulnerability, if these texts or the section [Security](README.md#security) of the README give it. A method that goes around one of these settings is a vulnerability, if these texts do not give the method.
