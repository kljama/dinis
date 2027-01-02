# 0004. Dashboard design version 4, and jsdom for its tests

Status: accepted. For version 2.0.0.

## Problem

The dashboard had four pages: Overview, Hosts, Subnets, and Settings. Hosts and subnets are the same data in two views. To find one host or one subnet, a user must first select the correct page.

The dashboard is approximately 3,000 lines of JavaScript, and Go tests cannot run it. Its behavior tests were outside the repository, and CI did not run them. Reviews found faults that only these tests can find, for example a Save of the settings that wrote incorrect values.

## Decision

### Design

The dashboard gets the design "version 4", without its fleet map:

- Three places: **Status**, **Explore** (hosts and subnets together), and **Settings**.
- The places are in a rail on the left. On a phone, they are in a bar at the bottom.
- One search for subnets and hosts, which you can open from each place.
- A light theme and a dark theme.

The change is in steps. After each step, each function of the dashboard is available. The first steps move the content of the previous pages to the new places. Subsequent steps replace this content.

New code is in its own JavaScript modules, which `app.js` imports. A browser gets the URL of a module without a version. Thus DINIS tells the browser to examine these files on each load of the page.

The rules for the dashboard do not change: no build step, no external resource, and the same Content Security Policy.

### jsdom, only for development

The behavior tests are in `test/ui`. They run the files of the dashboard in [jsdom](https://github.com/jsdom/jsdom), with the test runner of Node.js. The tests control each response of the API and the clock of the page.

jsdom is a package of a different project. These rules keep it apart from DINIS:

- It is a development dependency in `test/ui/package.json`, with an exact version. `package-lock.json` has the version and the checksum of each package.
- CI installs with `npm ci --ignore-scripts`, in a job that can only read the repository.
- The Go module, the program, and the Docker build context do not have `test/ui`.
- Dependabot makes a pull request for a new version.

## Results

- If a change of the dashboard changes a request, or causes a failure of a behavior test, CI shows it.
- To run the tests, a person who changes the dashboard must have Node.js. To build DINIS, Node.js is not necessary.
- jsdom is not a browser. It does not make a layout. It cannot show a fault of the style sheet, of the width of the screen, or of one browser. A person must examine these in a browser.
- jsdom does not run JavaScript modules. The tests run them with the module `vm` of Node.js, which is experimental. A new version of Node.js can make a change of the tests necessary.
- The job **Dashboard Tests** is not one of the mandatory checks of the branch `main`.

## Alternatives

- **A full browser in CI** (for example Playwright). It can also examine the layout. But for this, a browser of some hundred megabytes and a DINIS that operates are necessary. We can add this in a subsequent step.
- **A DOM of our own for the tests.** No dependency, but a large quantity of test code, with its own faults.
