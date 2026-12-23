package ionlink

import _ "embed"

// LicenseText is the IonLink BSD-3-Clause license from the repository root.
//
//go:embed LICENSE
var LicenseText string

// ThirdPartyLicenses is the third-party notice file from the repository root.
//
//go:embed THIRD_PARTY_LICENSES
var ThirdPartyLicenses string

// GoMod is the module file from the repository root.
//
//go:embed go.mod
var GoMod string
