// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDial(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer silent.Close()
	tlsServer := httptest.NewTLSServer(nil)
	defer tlsServer.Close()

	conn, err := dial(&Source{Host: " , ldap://127.0.0.1:1 , 127.0.0.1 , ", Port: int(netip.MustParseAddrPort(silent.Addr().String()).Port())})
	require.NoError(t, err)
	conn.Close()

	start := time.Now()
	conn, err = dial(&Source{Host: fmt.Sprintf("ldaps://%s, ldaps://%s", silent.Addr(), tlsServer.Listener.Addr()), SecurityProtocol: SecurityProtocolLDAPS, SkipVerify: true})
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 10*time.Second)
	conn.Close()

	_, err = dial(&Source{Host: "ldaps://127.0.0.1:1, ldap://127.0.0.1", SecurityProtocol: SecurityProtocolStartTLS})
	assert.ErrorContains(t, err, "ldaps://127.0.0.1:1: ")
	assert.ErrorContains(t, err, "ldap://127.0.0.1: unsupported LDAP URL")

	_, err = dial(&Source{Host: " , "})
	assert.EqualError(t, err, "no LDAP host configured")
}

func TestNewSearchResultFromEntry(t *testing.T) {
	// LDAP attribute names are case-insensitive: the configured attribute names must match the
	// attributes returned by the server regardless of case (e.g. "samaccountname" vs "sAMAccountName")
	entry := ldap.NewEntry("CN=Billy Bob,OU=users,DC=example,DC=com", map[string][]string{
		"sAMAccountName": {"BBob"},
		"givenName":      {"Billy"},
		"sn":             {"Bob"},
		"mail":           {"bbob@example.com"},
		"sshPublicKey":   {"ssh-ed25519 AAAA1", "ssh-ed25519 AAAA2"},
		"jpegPhoto":      {"avatar"},
		"uidNumber":      {"1001"},
	})
	source := &Source{
		AttributeUsername:     "samaccountname",
		AttributeName:         "GIVENNAME",
		AttributeSurname:      "SN",
		AttributeMail:         "Mail",
		AttributeSSHPublicKey: "sshpublickey",
		AttributeAvatar:       "JPEGPHOTO",
		UserUID:               "uidnumber",
	}

	sr := source.newSearchResultFromEntry(entry)
	assert.Equal(t, "BBob", sr.Username)
	assert.Equal(t, "bbob", sr.LowerName)
	assert.Equal(t, "Billy", sr.Name)
	assert.Equal(t, "Bob", sr.Surname)
	assert.Equal(t, "bbob@example.com", sr.Mail)
	assert.Equal(t, []string{"ssh-ed25519 AAAA1", "ssh-ed25519 AAAA2"}, sr.SSHPublicKey)
	assert.Equal(t, []byte("avatar"), sr.Avatar)
	assert.Equal(t, "1001", source.getUserAttributeListedInGroup(entry))

	// optional attributes are not read when not configured
	source.AttributeSSHPublicKey = ""
	source.AttributeAvatar = " "
	sr = source.newSearchResultFromEntry(entry)
	assert.Nil(t, sr.SSHPublicKey)
	assert.Nil(t, sr.Avatar)
}
