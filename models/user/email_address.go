// Copyright 2016 The Gogs Authors. All rights reserved.
// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/modules/base"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/modules/validation"

	"xorm.io/builder"
)

// ErrEmailAlreadyUsed represents a "EmailAlreadyUsed" kind of error.
type ErrEmailAlreadyUsed struct {
	Email string
}

// IsErrEmailAlreadyUsed checks if an error is a ErrEmailAlreadyUsed.
func IsErrEmailAlreadyUsed(err error) bool {
	_, ok := err.(ErrEmailAlreadyUsed)
	return ok
}

func (err ErrEmailAlreadyUsed) Error() string {
	return fmt.Sprintf("e-mail already in use [email: %s]", err.Email)
}

func (err ErrEmailAlreadyUsed) Unwrap() error {
	return util.ErrAlreadyExist
}

// ErrEmailAddressNotExist email address not exist
type ErrEmailAddressNotExist struct {
	Email string
}

// IsErrEmailAddressNotExist checks if an error is an ErrEmailAddressNotExist
func IsErrEmailAddressNotExist(err error) bool {
	_, ok := err.(ErrEmailAddressNotExist)
	return ok
}

func (err ErrEmailAddressNotExist) Error() string {
	return fmt.Sprintf("Email address does not exist [email: %s]", err.Email)
}

func (err ErrEmailAddressNotExist) Unwrap() error {
	return util.ErrNotExist
}

// ErrPrimaryEmailCannotDelete primary email address cannot be deleted
type ErrPrimaryEmailCannotDelete struct {
	Email string
}

// IsErrPrimaryEmailCannotDelete checks if an error is an ErrPrimaryEmailCannotDelete
func IsErrPrimaryEmailCannotDelete(err error) bool {
	_, ok := err.(ErrPrimaryEmailCannotDelete)
	return ok
}

func (err ErrPrimaryEmailCannotDelete) Error() string {
	return fmt.Sprintf("Primary email address cannot be deleted [email: %s]", err.Email)
}

func (err ErrPrimaryEmailCannotDelete) Unwrap() error {
	return util.ErrInvalidArgument
}

// EmailAddress is the list of all email addresses of a user. It also contains the
// primary email address which is saved in user table.
type EmailAddress struct {
	ID          int64  `xorm:"pk autoincr"`
	UID         int64  `xorm:"INDEX NOT NULL"`
	Email       string `xorm:"UNIQUE NOT NULL"`
	LowerEmail  string `xorm:"UNIQUE NOT NULL"`
	IsActivated bool
	IsPrimary   bool `xorm:"DEFAULT(false) NOT NULL"`
}

func init() {
	db.RegisterModel(new(EmailAddress))
}

// BeforeInsert will be invoked by XORM before inserting a record
func (email *EmailAddress) BeforeInsert() {
	if email.LowerEmail == "" {
		email.LowerEmail = strings.ToLower(email.Email)
	}
}

func InsertEmailAddress(ctx context.Context, email *EmailAddress) (*EmailAddress, error) {
	if isOthers, err := IsNoReplyEmailOfOtherUser(ctx, email.Email, email.UID); err != nil {
		return nil, err
	} else if isOthers {
		return nil, ErrEmailAlreadyUsed{Email: email.Email}
	}
	if err := db.Insert(ctx, email); err != nil {
		return nil, err
	}
	return email, nil
}

type ErrEmailInvalid string

func (err ErrEmailInvalid) Error() string {
	return string(err)
}

func (err ErrEmailInvalid) Unwrap() error {
	return util.ErrInvalidArgument
}

// ValidateEmail check if email is a valid & allowed address
func ValidateEmail(email string) error {
	if !validation.IsEmailAddressValid(email) {
		return ErrEmailInvalid("email address is invalid: " + email)
	}
	if !IsEmailDomainAllowed(email) {
		return ErrEmailInvalid("email domain is not allowed: " + email)
	}
	return nil
}

// ValidateEmailForAdmin check if email is a valid address when admins manually add or edit users
func ValidateEmailForAdmin(email string) error {
	// In this case we do not need to check the email domain
	if !validation.IsEmailAddressValid(email) {
		return ErrEmailInvalid("email address is invalid: " + email)
	}
	return nil
}

func GetEmailAddressByEmail(ctx context.Context, email string) (*EmailAddress, error) {
	ea := &EmailAddress{}
	if has, err := db.GetEngine(ctx).Where("lower_email=?", strings.ToLower(email)).Get(ea); err != nil {
		return nil, err
	} else if !has {
		return nil, ErrEmailAddressNotExist{email}
	}
	return ea, nil
}

func GetEmailAddressOfUser(ctx context.Context, email string, uid int64) (*EmailAddress, error) {
	ea := &EmailAddress{}
	if has, err := db.GetEngine(ctx).Where("lower_email=? AND uid=?", strings.ToLower(email), uid).Get(ea); err != nil {
		return nil, err
	} else if !has {
		return nil, ErrEmailAddressNotExist{email}
	}
	return ea, nil
}

func GetPrimaryEmailAddressOfUser(ctx context.Context, uid int64) (*EmailAddress, error) {
	ea := &EmailAddress{}
	if has, err := db.GetEngine(ctx).Where("uid=? AND is_primary=?", uid, true).Get(ea); err != nil {
		return nil, err
	} else if !has {
		return nil, ErrEmailAddressNotExist{}
	}
	return ea, nil
}

// GetEmailAddresses returns all email addresses belongs to given user.
func GetEmailAddresses(ctx context.Context, uid int64) ([]*EmailAddress, error) {
	emails := make([]*EmailAddress, 0, 5)
	if err := db.GetEngine(ctx).
		Where("uid=?", uid).
		Asc("id").
		Find(&emails); err != nil {
		return nil, err
	}
	return emails, nil
}

// GetEmailAddressByID gets a user's email address by ID
func GetEmailAddressByID(ctx context.Context, uid, id int64) (*EmailAddress, error) {
	// User ID is required for security reasons
	email := &EmailAddress{UID: uid}
	if has, err := db.GetEngine(ctx).ID(id).Get(email); err != nil {
		return nil, err
	} else if !has {
		return nil, nil //nolint:nilnil // return nil to indicate that the object does not exist
	}
	return email, nil
}

// IsEmailActive check if email is activated with a different emailID
func IsEmailActive(ctx context.Context, email string, excludeEmailID int64) (bool, error) {
	if len(email) == 0 {
		return true, nil
	}

	// Can't filter by boolean field unless it's explicit
	cond := builder.NewCond()
	cond = cond.And(builder.Eq{"lower_email": strings.ToLower(email)}, builder.Neq{"id": excludeEmailID})
	if setting.Service.RegisterEmailConfirm {
		// Inactive (unvalidated) addresses don't count as active if email validation is required
		cond = cond.And(builder.Eq{"is_activated": true})
	}

	var em EmailAddress
	if has, err := db.GetEngine(ctx).Where(cond).Get(&em); has || err != nil {
		if has {
			log.Info("isEmailActive(%q, %d) found duplicate in email ID %d", email, excludeEmailID, em.ID)
		}
		return has, err
	}

	return false, nil
}

// IsEmailUsed returns true if the email has been used.
func IsEmailUsed(ctx context.Context, email string) (bool, error) {
	if len(email) == 0 {
		return true, nil
	}

	if has, err := db.GetEngine(ctx).Where("lower_email=?", strings.ToLower(email)).Get(&EmailAddress{}); has || err != nil {
		return has, err
	}
	return IsNoReplyEmailOfOtherUser(ctx, email, 0)
}

// IsNoReplyEmailOfOtherUser checks the no-reply forms that GetUserByEmail resolves to a user without them being stored
func IsNoReplyEmailOfOtherUser(ctx context.Context, email string, uid int64) (bool, error) {
	localPart, ok := strings.CutSuffix(strings.ToLower(email), "@"+strings.ToLower(setting.Service.NoReplyAddress))
	if !ok {
		return false, nil
	}
	name, id := parseLocalPartToNameID(localPart)
	if id != 0 { // reserve even unassigned IDs for their eventual owners
		return id != uid, nil
	}
	return db.Exist[User](ctx, builder.Eq{"lower_name": name}.And(builder.Neq{"id": uid}))
}

// ActivateEmail activates the email address to given user.
func ActivateEmail(ctx context.Context, email *EmailAddress) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		return updateActivation(ctx, email, true)
	})
}

// MarkPrimaryEmailActivated marks the primary email of a user as activated without changing the account
func MarkPrimaryEmailActivated(ctx context.Context, uid int64) error {
	_, err := db.GetEngine(ctx).Where("uid=? AND is_primary=?", uid, true).Cols("is_activated").Update(&EmailAddress{IsActivated: true})
	return err
}

func updateActivation(ctx context.Context, email *EmailAddress, activate bool) error {
	user, err := GetUserByID(ctx, email.UID)
	if err != nil {
		return err
	}
	if user.Rands, err = GetUserSalt(); err != nil {
		return err
	}
	email.IsActivated = activate
	if _, err := db.GetEngine(ctx).ID(email.ID).Cols("is_activated").Update(email); err != nil {
		return err
	}
	return UpdateUserCols(ctx, user, "rands")
}

func MakeActiveEmailPrimary(ctx context.Context, ownerID, emailID int64) error {
	return makeEmailPrimaryInternal(ctx, ownerID, emailID, true)
}

func MakeInactiveEmailPrimary(ctx context.Context, ownerID, emailID int64) error {
	return makeEmailPrimaryInternal(ctx, ownerID, emailID, false)
}

func makeEmailPrimaryInternal(ctx context.Context, ownerID, emailID int64, isActive bool) error {
	email := &EmailAddress{}
	if has, err := db.GetEngine(ctx).ID(emailID).
		Where(builder.Eq{
			"uid":          ownerID,
			"is_activated": isActive,
		}).
		Get(email); err != nil {
		return err
	} else if !has {
		return ErrEmailAddressNotExist{}
	}

	user := &User{}
	if has, err := db.GetEngine(ctx).ID(email.UID).Get(user); err != nil {
		return err
	} else if !has {
		return ErrUserNotExist{UID: email.UID}
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		sess := db.GetEngine(ctx)

		// 1. Update user table
		user.Email = email.Email
		if _, err := sess.ID(user.ID).Cols("email").Update(user); err != nil {
			return err
		}

		// 2. Update old primary email
		if _, err := sess.Where("uid=? AND is_primary=?", email.UID, true).Cols("is_primary").Update(&EmailAddress{
			IsPrimary: false,
		}); err != nil {
			return err
		}

		// 3. update new primary email
		email.IsPrimary = true
		if _, err := sess.ID(email.ID).Cols("is_primary").Update(email); err != nil {
			return err
		}

		return nil
	})
}

// ChangeInactivePrimaryEmail replaces the inactive primary email of a given user
func ChangeInactivePrimaryEmail(ctx context.Context, uid int64, oldEmailAddr, newEmailAddr string) error {
	rands, err := GetUserSalt()
	if err != nil {
		return err
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		cnt, err := db.GetEngine(ctx).Where(builder.Eq{"id": uid, "is_active": false}).Cols("rands").Update(&User{Rands: rands}) // serialize email changes with activation
		if err != nil {
			return err
		} else if cnt == 0 {
			return ErrUserNotExist{UID: uid}
		}
		if _, err := db.GetEngine(ctx).Where(builder.Eq{"uid": uid, "lower_email": strings.ToLower(oldEmailAddr)}).Delete(&EmailAddress{}); err != nil {
			return err
		}
		newEmail, err := InsertEmailAddress(ctx, &EmailAddress{UID: uid, Email: newEmailAddr})
		if err != nil {
			return err
		}
		return MakeInactiveEmailPrimary(ctx, uid, newEmail.ID)
	})
}

func ActivateUserWithPrimaryEmail(ctx context.Context, u *User) error {
	rands, err := GetUserSalt()
	if err != nil {
		return err
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		cnt, err := db.GetEngine(ctx).Where(builder.Eq{"id": u.ID, "email": u.Email, "is_active": u.IsActive}).
			Cols("is_active", "rands").Update(&User{IsActive: true, Rands: rands}) // leave a concurrently deactivated account inactive
		if err != nil {
			return err
		} else if cnt == 0 {
			return ErrUserNotExist{UID: u.ID}
		}
		u.IsActive = true
		return ActivateUserEmail(ctx, u.ID, u.Email, true)
	})
}

// VerifyActiveEmailCode verifies active email code when active account
func VerifyActiveEmailCode(ctx context.Context, code, email string) *EmailAddress {
	if user := GetVerifyUser(ctx, code); user != nil {
		// time limit code
		prefix := code[:base.TimeLimitCodeLength]
		opts := &TimeLimitCodeOptions{Purpose: TimeLimitCodeActivateEmail, NewEmail: email}
		data := makeTimeLimitCodeHashData(opts, user)
		if base.VerifyTimeLimitCode(time.Now(), data, setting.Service.ActiveCodeLives, prefix) {
			emailAddress, has, _ := db.Get[EmailAddress](ctx, builder.Eq{"uid": user.ID, "email": email})
			if has {
				return emailAddress
			}
		}
	}
	return nil
}

// SearchEmailOrderBy is used to sort the results from AdminSearchEmails()
type SearchEmailOrderBy string

func (s SearchEmailOrderBy) String() string {
	return string(s)
}

// Strings for sorting result
const (
	SearchEmailOrderByEmail        SearchEmailOrderBy = "email_address.lower_email ASC, email_address.is_primary DESC, email_address.id ASC"
	SearchEmailOrderByEmailReverse SearchEmailOrderBy = "email_address.lower_email DESC, email_address.is_primary ASC, email_address.id DESC"
	SearchEmailOrderByName         SearchEmailOrderBy = "`user`.lower_name ASC, email_address.is_primary DESC, email_address.id ASC"
	SearchEmailOrderByNameReverse  SearchEmailOrderBy = "`user`.lower_name DESC, email_address.is_primary ASC, email_address.id DESC"
)

// SearchEmailOptions are options to search e-mail addresses for the admin panel
type SearchEmailOptions struct {
	db.ListOptions
	Keyword     string
	SortType    SearchEmailOrderBy
	IsPrimary   optional.Option[bool]
	IsActivated optional.Option[bool]
}

// SearchEmailResult is an e-mail address found in the user or email_address table
type SearchEmailResult struct {
	ID          int64
	UID         int64
	Email       string
	IsActivated bool
	IsPrimary   bool
	// From User
	Name     string
	FullName string
}

// AdminSearchEmails takes options i.e. keyword and part of email name to search,
// it returns results in given range and number of total results.
func AdminSearchEmails(ctx context.Context, opts *SearchEmailOptions) ([]*SearchEmailResult, int64, error) {
	cond := builder.In("`user`.`type`", AdminListedUserTypes) // include bots like the admin user list does
	if len(opts.Keyword) > 0 {
		likeStr := "%" + strings.ToLower(opts.Keyword) + "%"
		cond = cond.And(builder.Or(
			builder.Like{"lower(`user`.full_name)", likeStr},
			builder.Like{"`user`.lower_name", likeStr},
			builder.Like{"email_address.lower_email", likeStr},
		))
	}

	if opts.IsPrimary.Has() {
		cond = cond.And(builder.Eq{"email_address.is_primary": opts.IsPrimary.Value()})
	}

	if opts.IsActivated.Has() {
		cond = cond.And(builder.Eq{"email_address.is_activated": opts.IsActivated.Value()})
	}

	count, err := db.GetEngine(ctx).Join("INNER", "`user`", "`user`.id = email_address.uid").
		Where(cond).Count(new(EmailAddress))
	if err != nil {
		return nil, 0, fmt.Errorf("Count: %w", err)
	}

	orderby := opts.SortType.String()
	if orderby == "" {
		orderby = SearchEmailOrderByEmail.String()
	}

	opts.SetDefaultValues()

	emails := make([]*SearchEmailResult, 0, opts.PageSize)
	err = db.GetEngine(ctx).Table("email_address").
		Select("email_address.*, `user`.name, `user`.full_name").
		Join("INNER", "`user`", "`user`.id = email_address.uid").
		Where(cond).
		OrderBy(orderby).
		Limit(opts.PageSize, (opts.Page-1)*opts.PageSize).
		Find(&emails)

	return emails, count, err
}

// ActivateUserEmail will change the activated state of an email address,
// either primary or secondary (all in the email_address table)
func ActivateUserEmail(ctx context.Context, userID int64, email string, activate bool) (err error) {
	return db.WithTx(ctx, func(ctx context.Context) error {
		// Activate/deactivate a user's secondary email address
		// First check if there's another user active with the same address
		addr, exist, err := db.Get[EmailAddress](ctx, builder.Eq{"uid": userID, "lower_email": strings.ToLower(email)})
		if err != nil {
			return err
		} else if !exist {
			return fmt.Errorf("no such email: %d (%s)", userID, email)
		}

		if addr.IsActivated == activate {
			// Already in the desired state; no action
			return nil
		}
		if activate {
			if used, err := IsEmailActive(ctx, email, addr.ID); err != nil {
				return fmt.Errorf("unable to check isEmailActive() for %s: %w", email, err)
			} else if used {
				return ErrEmailAlreadyUsed{Email: email}
			}
		}
		if err = updateActivation(ctx, addr, activate); err != nil {
			return fmt.Errorf("unable to updateActivation() for %d:%s: %w", addr.ID, addr.Email, err)
		}

		// Activate/deactivate a user's primary email address and account
		if addr.IsPrimary {
			user, exist, err := db.Get[User](ctx, builder.Eq{"id": userID})
			if err != nil {
				return err
			} else if !exist || !strings.EqualFold(user.Email, email) {
				return fmt.Errorf("no user with ID: %d and Email: %s", userID, email)
			}

			// The user's activation state should be synchronized with the primary email
			if user.IsActive != activate {
				user.IsActive = activate
				if user.Rands, err = GetUserSalt(); err != nil {
					return fmt.Errorf("unable to generate salt: %w", err)
				}
				if err = UpdateUserCols(ctx, user, "is_active", "rands"); err != nil {
					return fmt.Errorf("unable to updateUserCols() for user ID: %d: %w", userID, err)
				}
			}
		}
		return nil
	})
}

func IsEmailDomainAllowed(email string) bool {
	localPart, _, _ := strings.CutLast(email, "@")
	if strings.ContainsAny(localPart, "%!") && (len(setting.Service.EmailDomainAllowList) > 0 || len(setting.Service.EmailDomainBlockList) > 0) {
		return false // percent-hack and bang-path local parts can route mail to a domain other than the listed one
	}
	if len(setting.Service.EmailDomainAllowList) == 0 {
		return !validation.IsEmailDomainListed(setting.Service.EmailDomainBlockList, email)
	}

	return validation.IsEmailDomainListed(setting.Service.EmailDomainAllowList, email)
}

func GetActivatedEmailAddresses(ctx context.Context, uid int64) ([]string, error) {
	emails := make([]string, 0, 2)
	if err := db.GetEngine(ctx).Table("email_address").Select("email").
		Where("uid=? AND is_activated=?", uid, true).Asc("id").
		Find(&emails); err != nil {
		return nil, err
	}
	return emails, nil
}
