package client

import (
	"context"
	"errors"
	"net/http"
)

var ErrInvalidCode = errors.New("incorrect or expired code, use the latest email or run blobhound verify again")

func (c *Client) RequestCode(ctx context.Context, address string) error {
	if c.bucket != nil {
		return errors.New("your S3 bucket needs no email verification")
	}
	err := c.request(ctx, http.MethodPost, "/email/request", map[string]string{"email": address}, nil, http.StatusNoContent, 0)
	switch err {
	case httpError(http.StatusConflict):
		return errors.New("this identity is already verified, use the same keys on your other devices")
	case httpError(http.StatusBadRequest):
		return errors.New("enter a single valid email address")
	case httpError(http.StatusTooManyRequests):
		return errors.New("HTTP 429, verification limit reached, wait at least a minute before requesting another code")
	}
	return err
}

func (c *Client) VerifyCode(ctx context.Context, code string) error {
	if c.bucket != nil {
		return errors.New("your S3 bucket needs no email verification")
	}
	err := c.request(ctx, http.MethodPost, "/email/verify", map[string]string{"code": code}, nil, http.StatusNoContent, 0)
	switch err {
	case httpError(http.StatusConflict):
		return errors.New("this email or identity is already linked, restore your original identity to use it")
	case httpError(http.StatusBadRequest), httpError(http.StatusUnprocessableEntity):
		return ErrInvalidCode
	}
	return err
}
