// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package incoming

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serveFakeIMAP emulates a server (like Aliyun Mail) which rejects the CHARSET argument of SEARCH with a plain BAD response
func serveFakeIMAP(conn net.Conn, searchCommands chan<- string) {
	defer conn.Close()
	defer close(searchCommands)
	r := bufio.NewReader(conn)
	write := func(s string) {
		_, _ = fmt.Fprint(conn, s+"\r\n")
	}
	write("* PREAUTH IMAP4rev1 ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		tag, cmd, _ := strings.Cut(line, " ")
		name, _, _ := strings.Cut(cmd, " ")
		switch strings.ToUpper(name) {
		case "SELECT":
			write("* 2 EXISTS")
			write("* FLAGS (\\Answered \\Seen \\Deleted \\Draft \\Flagged)")
			write(tag + " OK [READ-WRITE] SELECT completed")
		case "SEARCH":
			searchCommands <- cmd
			if strings.Contains(strings.ToUpper(cmd), "CHARSET") {
				write(tag + " BAD invalid command or parameters")
			} else {
				write("* SEARCH 1 2")
				write(tag + " OK SEARCH completed")
			}
		case "LOGOUT":
			write("* BYE logging out")
			write(tag + " OK LOGOUT completed")
			return
		default:
			write(tag + " BAD unknown command")
		}
	}
}

func TestSearchMessagesWithoutCharset(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	searchCommands := make(chan string, 10)
	go serveFakeIMAP(serverConn, searchCommands)

	c, err := client.New(clientConn)
	require.NoError(t, err)
	defer c.Logout()

	criteria := imap.NewSearchCriteria()
	criteria.WithoutFlags = []string{imap.SeenFlag}
	criteria.Smaller = 10485760

	_, err = searchMessages(c, criteria)
	assert.ErrorIs(t, err, client.ErrNoMailboxSelected)

	_, err = c.Select("INBOX", false)
	require.NoError(t, err)

	ids, err := searchMessages(c, criteria)
	require.NoError(t, err)
	assert.Equal(t, []uint32{1, 2}, ids)

	cmd := <-searchCommands
	assert.NotContains(t, strings.ToUpper(cmd), "CHARSET")
	assert.Contains(t, cmd, "UNSEEN")
	assert.Contains(t, cmd, "SMALLER 10485760")
}
