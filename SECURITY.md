# Security

## Report a vulnerability

Do not write about a vulnerability in a public place, for example in a pull request.

Send a private report on GitHub: open <https://github.com/kljama/dinis/security/advisories/new>. You need a GitHub account. Only the maintainer of DINIS and you can read the report.

Write in the report:

- the version of DINIS (`dinis -version`, or the first lines of the log), and how you installed it
- the steps that show the problem
- what an attacker can do with it

Do not send tokens, passwords, or the data of your network.

## Versions with corrections

Only the newest version gets corrections. [CHANGELOG.md](CHANGELOG.md) has the changes of each version.

## Known limits

The default settings are for a safe test network: for example, DINIS has no authentication without `DINIS_API_TOKEN`. The [security manual](docs/security.md) has the settings for other networks. A default that this manual or the section [Security](README.md#security) of the README describes is not a vulnerability. A way around one of these settings is one.
