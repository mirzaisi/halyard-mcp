//go:build !production

package main

// A build without the production tag would run the toolkit in development
// mode: developer tools on, and FRONTEND_DEVSERVER_URL could point the window
// at any web server. main refuses to start such a build.
const production = false
