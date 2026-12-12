// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"

	"github.com/golang-jwt/jwt/v5"
)

func NewRegisteredClaims(ttl time.Duration) jwt.RegisteredClaims {
	now := time.Now()
	return jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		NotBefore: jwt.NewNumericDate(now),
	}
}

func SignGeneralJWTToken(claims jwt.Claims) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(setting.GetGeneralTokenSigningSecret())
}

func ExtractAuthorizationToken(req *http.Request) (string, error) {
	h := req.Header.Get("Authorization")
	if h == "" {
		return "", nil
	}

	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 {
		log.Error("split token failed: %s", h)
		return "", errors.New("split token failed")
	}

	return parts[1], nil
}

func ParseGeneralJWTToken[T jwt.Claims](tokenStr string, claims T) (T, error) {
	var zero T
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return setting.GetGeneralTokenSigningSecret(), nil
	})
	if err != nil {
		return zero, err
	}

	c, ok := token.Claims.(T)
	if !token.Valid || !ok {
		return zero, errors.New("invalid token claim")
	}
	return c, nil
}
