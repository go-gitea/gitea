// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"gitea.dev/modules/log"
)

// StorageType is a type of Storage
type StorageType string

const (
	// LocalStorageType is the type descriptor for local storage
	LocalStorageType StorageType = "local"
	// S3StorageType is the type descriptor for S3-compatible storage
	S3StorageType StorageType = "s3"
	// AzureBlobStorageType is the type descriptor for azure blob storage
	AzureBlobStorageType   StorageType = "azureblob"
	legacyMinioStorageType StorageType = "minio" // deprecated alias of S3StorageType
)

var storageTypes = []StorageType{
	LocalStorageType,
	S3StorageType,
	AzureBlobStorageType,
	legacyMinioStorageType,
}

// IsValidStorageType returns true if the given storage type is valid
func IsValidStorageType(storageType StorageType) bool {
	return slices.Contains(storageTypes, storageType)
}

// S3StorageConfig represents the configuration for an S3-compatible storage
type S3StorageConfig struct {
	// Allows the storage driver to redirect to authenticated URLs to serve files directly
	// Currently, only `s3` and `azureblob` is supported.
	ServeDirect bool `ini:"SERVE_DIRECT"`

	// S3 endpoint to connect only available when STORAGE_TYPE is `s3`.
	// The S3_* options were named MINIO_* in earlier releases, the old names are deprecated.
	Endpoint string `ini:"S3_ENDPOINT" json:",omitempty"`

	// S3 access key ID to connect only available when STORAGE_TYPE is `s3`.
	// If not provided and STORAGE_TYPE is `s3`, will search for credentials in known
	// environment variables (AWS_ACCESS_KEY_ID, MINIO_ROOT_USER), credentials files
	// (~/.aws/credentials, ~/.mc/config.json), and EC2 instance metadata.
	AccessKeyID string `ini:"S3_ACCESS_KEY_ID" json:",omitempty"`

	// S3 secret access key to connect only available when STORAGE_TYPE is `s3`
	SecretAccessKey string `ini:"S3_SECRET_ACCESS_KEY" json:",omitempty"`

	// Preferred IAM Endpoint to override the underlying S3 client's default IAM Endpoint resolution only available when STORAGE_TYPE is `s3`.
	// If not provided and STORAGE_TYPE is `s3`, will search for and derive endpoint from known environment variables
	// (AWS_CONTAINER_AUTHORIZATION_TOKEN, AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE, AWS_CONTAINER_CREDENTIALS_RELATIVE_URI,
	// AWS_CONTAINER_CREDENTIALS_FULL_URI, AWS_WEB_IDENTITY_TOKEN_FILE, AWS_ROLE_ARN, AWS_ROLE_SESSION_NAME, AWS_REGION),
	// or the DefaultIAMRoleEndpoint if not provided otherwise.
	IamEndpoint string `ini:"S3_IAM_ENDPOINT" json:",omitempty"`

	// S3 bucket to store the data only available when STORAGE_TYPE is `s3`
	Bucket string `ini:"S3_BUCKET" json:",omitempty"`

	// S3 location to create bucket only available when STORAGE_TYPE is `s3`
	Location string `ini:"S3_LOCATION" json:",omitempty"`

	// S3 base path on the bucket only available when STORAGE_TYPE is `s3`
	BasePath string `ini:"S3_BASE_PATH" json:",omitempty"`

	// S3 enabled ssl only available when STORAGE_TYPE is `s3`
	UseSSL bool `ini:"S3_USE_SSL"`

	// S3 skip SSL verification available when STORAGE_TYPE is `s3`
	InsecureSkipVerify bool `ini:"S3_INSECURE_SKIP_VERIFY"`

	// S3 checksum algorithm: default (for MinIO or AWS S3) or md5 (for Cloudflare or Backblaze)
	ChecksumAlgorithm string `ini:"S3_CHECKSUM_ALGORITHM" json:",omitempty"`

	// S3 bucket lookup method defaults to auto mode; set it to `dns` for virtual host style or `path` for path style, only available when STORAGE_TYPE is `s3`
	BucketLookUpType string `ini:"S3_BUCKET_LOOKUP_TYPE" json:",omitempty"`
}

// minioToS3KeyRenames is a slice, not a map, for stable startup-log order
var minioToS3KeyRenames = []struct{ oldKey, newKey string }{
	{"MINIO_ACCESS_KEY_ID", "S3_ACCESS_KEY_ID"},
	{"MINIO_BASE_PATH", "S3_BASE_PATH"},
	{"MINIO_BUCKET", "S3_BUCKET"},
	{"MINIO_BUCKET_LOOKUP_TYPE", "S3_BUCKET_LOOKUP_TYPE"},
	{"MINIO_CHECKSUM_ALGORITHM", "S3_CHECKSUM_ALGORITHM"},
	{"MINIO_ENDPOINT", "S3_ENDPOINT"},
	{"MINIO_IAM_ENDPOINT", "S3_IAM_ENDPOINT"},
	{"MINIO_INSECURE_SKIP_VERIFY", "S3_INSECURE_SKIP_VERIFY"},
	{"MINIO_LOCATION", "S3_LOCATION"},
	{"MINIO_SECRET_ACCESS_KEY", "S3_SECRET_ACCESS_KEY"},
	{"MINIO_USE_SSL", "S3_USE_SSL"},
}

// migrateDeprecatedStorageKeys copies all keys before deleting any, so `%(MINIO_*)s` interpolations still resolve
func migrateDeprecatedStorageKeys(rootCfg ConfigProvider) {
	sections := rootCfg.Sections()
	for _, sec := range sections {
		for _, rename := range minioToS3KeyRenames {
			if oldKey := ConfigSectionKey(sec, rename.oldKey); oldKey != nil && ConfigSectionKey(sec, rename.newKey) == nil {
				_, _ = sec.NewKey(rename.newKey, oldKey.String())
			}
		}
	}
	for _, sec := range sections {
		for _, rename := range minioToS3KeyRenames {
			if ConfigSectionKey(sec, rename.oldKey) != nil {
				LogStartupProblem(1, log.WARN, "Deprecation: config option `[%s].%s` present, please use `[%s].%s` instead", sec.Name(), rename.oldKey, sec.Name(), rename.newKey)
				sec.DeleteKey(rename.oldKey)
			}
		}
	}
}

func (cfg *S3StorageConfig) ToShadow() {
	if cfg.AccessKeyID != "" {
		cfg.AccessKeyID = "******"
	}
	if cfg.SecretAccessKey != "" {
		cfg.SecretAccessKey = "******"
	}
}

type AzureBlobStorageConfig struct {
	// Azure Blob endpoint to connect only available when STORAGE_TYPE is `azureblob`,
	// e.g. https://accountname.blob.core.windows.net or http://127.0.0.1:10000/devstoreaccount1
	Endpoint string `ini:"AZURE_BLOB_ENDPOINT" json:",omitempty"`

	// Azure Blob account name to connect only available when STORAGE_TYPE is `azureblob`
	AccountName string `ini:"AZURE_BLOB_ACCOUNT_NAME" json:",omitempty"`

	// Azure Blob account key to connect only available when STORAGE_TYPE is `azureblob`
	AccountKey string `ini:"AZURE_BLOB_ACCOUNT_KEY" json:",omitempty"`

	// Azure Blob container to store the data only available when STORAGE_TYPE is `azureblob`
	Container string `ini:"AZURE_BLOB_CONTAINER" json:",omitempty"`

	// Azure Blob base path in the container only available when STORAGE_TYPE is `azureblob`
	BasePath    string `ini:"AZURE_BLOB_BASE_PATH" json:",omitempty"`
	ServeDirect bool   `ini:"SERVE_DIRECT"`
}

func (cfg *AzureBlobStorageConfig) ToShadow() {
	if cfg.AccountKey != "" {
		cfg.AccountKey = "******"
	}
	if cfg.AccountName != "" {
		cfg.AccountName = "******"
	}
}

// Storage represents configuration of storages
type Storage struct {
	Type            StorageType            // local or s3 or azureblob
	Path            string                 `json:",omitempty"` // for local type
	TemporaryPath   string                 `json:",omitempty"`
	S3Config        S3StorageConfig        // for s3 type
	AzureBlobConfig AzureBlobStorageConfig // for azureblob type
}

func (storage *Storage) ToShadowCopy() Storage {
	shadowStorage := *storage
	shadowStorage.S3Config.ToShadow()
	shadowStorage.AzureBlobConfig.ToShadow()
	return shadowStorage
}

func (storage *Storage) ServeDirect() bool {
	return (storage.Type == S3StorageType && storage.S3Config.ServeDirect) ||
		(storage.Type == AzureBlobStorageType && storage.AzureBlobConfig.ServeDirect)
}

const storageSectionName = "storage"

// storageOptions are the options of all sections which configure a storage
type storageOptions struct {
	// Storage type: "local" for local disk, "s3" for S3-compatible object storage, "azureblob" for Azure Blob storage,
	// or the name of a [storage.<name>] section
	StorageType string

	// Path for the "local" storage. Relative paths are resolved against APP_DATA_PATH.
	Path string
	S3StorageConfig
	AzureBlobStorageConfig
}

func defaultStorageOptions() storageOptions {
	return storageOptions{
		StorageType:            string(LocalStorageType),
		S3StorageConfig:        S3StorageConfig{Endpoint: "localhost:9000", Bucket: "gitea", Location: "us-east-1", ChecksumAlgorithm: "default", BucketLookUpType: "auto"},
		AzureBlobStorageConfig: AzureBlobStorageConfig{Container: "gitea"},
	}
}

func declareStorageOptions(sec ConfigSection, name string) {
	opts := defaultStorageOptions()
	if name != "" {
		opts.Path, opts.S3StorageConfig.BasePath, opts.AzureBlobStorageConfig.BasePath = name, name+"/", name+"/"
	}
	declareOptionsOf(sec, &opts)
}

func getDefaultStorageSection(rootCfg ConfigProvider) ConfigSection {
	storageSec := rootCfg.Section(storageSectionName)
	defaults := defaultStorageOptions()
	// all [storage.*] sections inherit these defaults, but only the storages which are loaded after the first one using [storage]
	setKeyDefault(storageSec, "STORAGE_TYPE", defaults.StorageType)
	setKeyDefault(storageSec, "S3_ENDPOINT", defaults.S3StorageConfig.Endpoint)
	setKeyDefault(storageSec, "S3_BUCKET", defaults.S3StorageConfig.Bucket)
	setKeyDefault(storageSec, "S3_LOCATION", defaults.S3StorageConfig.Location)
	setKeyDefault(storageSec, "S3_CHECKSUM_ALGORITHM", defaults.S3StorageConfig.ChecksumAlgorithm)
	setKeyDefault(storageSec, "S3_BUCKET_LOOKUP_TYPE", defaults.S3StorageConfig.BucketLookUpType)
	setKeyDefault(storageSec, "AZURE_BLOB_CONTAINER", defaults.AzureBlobStorageConfig.Container)
	return storageSec
}

// getStorage will find target section and extra special section first and then read override
// items from extra section
func getStorage(rootCfg ConfigProvider, name, typ string, sec ConfigSection) (*Storage, error) {
	if name == "" {
		return nil, errors.New("no name for storage")
	}

	if sec != nil {
		declareStorageOptions(sec, name)
	}
	targetSec, tp, err := getStorageTargetSection(rootCfg, name, typ, sec)
	if err != nil {
		return nil, err
	}

	overrideSec := getStorageOverrideSection(rootCfg, sec, tp, name)

	targetType := targetSec.Key("STORAGE_TYPE").String()
	switch targetType {
	case string(LocalStorageType):
		return getStorageForLocal(targetSec, overrideSec, tp, name), nil
	case string(legacyMinioStorageType):
		LogStartupProblem(1, log.WARN, "Deprecation: storage type `%s` for `%s` is deprecated, please use `%s` instead", legacyMinioStorageType, name, S3StorageType)
		fallthrough
	case string(S3StorageType):
		return getStorageForS3(targetSec, overrideSec, tp, name), nil
	case string(AzureBlobStorageType):
		return getStorageForAzureBlob(targetSec, overrideSec, tp, name), nil
	default:
		return nil, fmt.Errorf("unsupported storage type %q", targetType)
	}
}

type targetSecType int

const (
	targetSecIsTyp             targetSecType = iota // target section is [storage.type] which the type from parameter
	targetSecIsStorage                              // target section is [storage]
	targetSecIsDefault                              // target section is the default value
	targetSecIsStorageWithName                      // target section is [storage.name]
	targetSecIsSec                                  // target section is from the name seciont [name]
)

func getStorageSectionByType(rootCfg ConfigProvider, typ string) (ConfigSection, targetSecType, error) { //nolint:unparam // FIXME: targetSecType is always 0, wrong design?
	legacySecName := storageSectionName + "." + string(legacyMinioStorageType)
	targetSec, err := rootCfg.GetSection(storageSectionName + "." + typ)
	if err != nil && typ == string(S3StorageType) {
		targetSec, err = rootCfg.GetSection(legacySecName)
	}
	if err == nil && targetSec.Name() == legacySecName {
		LogStartupProblem(1, log.WARN, "Deprecation: storage section `[%s]` is deprecated, please rename it to `[%s.%s]` and use `STORAGE_TYPE = %s`", legacySecName, storageSectionName, S3StorageType, S3StorageType)
	}
	if err != nil {
		if !IsValidStorageType(StorageType(typ)) {
			return nil, 0, fmt.Errorf("get section via storage type %q failed: %v", typ, err)
		}
		// if typ is a valid storage type, but there is no [storage.local] or [storage.s3] section
		// it's not an error
		return nil, 0, nil
	}

	targetType := targetSec.Key("STORAGE_TYPE").String()
	if targetType == "" {
		if !IsValidStorageType(StorageType(typ)) {
			return nil, 0, fmt.Errorf("unknown storage type %q", typ)
		}
		targetSec.Key("STORAGE_TYPE").SetValue(typ)
	} else if !IsValidStorageType(StorageType(targetType)) {
		return nil, 0, fmt.Errorf("unknown storage type %q for section storage.%v", targetType, typ)
	}

	return targetSec, targetSecIsTyp, nil
}

func getStorageTargetSection(rootCfg ConfigProvider, name, typ string, sec ConfigSection) (ConfigSection, targetSecType, error) {
	// check typ first
	if typ == "" {
		if sec != nil { // check sec's type secondly
			typ = sec.Key("STORAGE_TYPE").String()
			if IsValidStorageType(StorageType(typ)) {
				if targetSec, tp, err := getStorageSectionByType(rootCfg, typ); targetSec != nil || err != nil {
					return targetSec, tp, err
				}
				return sec, targetSecIsSec, nil
			}
		}
	}

	if typ != "" {
		targetSec, tp, err := getStorageSectionByType(rootCfg, typ)
		if targetSec != nil || err != nil {
			return targetSec, tp, err
		}
	}

	// check storage name thirdly
	targetSec, _ := rootCfg.GetSection(storageSectionName + "." + name)
	if targetSec != nil {
		targetType := targetSec.Key("STORAGE_TYPE").String()
		switch targetType {
		case "":
			if targetSec.Key("PATH").String() == "" { // both storage type and path are empty, use default
				return getDefaultStorageSection(rootCfg), targetSecIsDefault, nil
			}

			targetSec.Key("STORAGE_TYPE").SetValue("local")
		default:
			targetSec, tp, err := getStorageSectionByType(rootCfg, targetType)
			if targetSec != nil || err != nil {
				return targetSec, tp, err
			}
		}

		return targetSec, targetSecIsStorageWithName, nil
	}

	return getDefaultStorageSection(rootCfg), targetSecIsDefault, nil
}

// getStorageOverrideSection override section will be read SERVE_DIRECT, PATH, S3_BASE_PATH, S3_BUCKET to override the targetsec when possible
func getStorageOverrideSection(rootConfig ConfigProvider, sec ConfigSection, targetSecType targetSecType, name string) ConfigSection {
	if targetSecType == targetSecIsSec {
		return nil
	}

	if sec != nil {
		return sec
	}

	if targetSecType != targetSecIsStorageWithName {
		nameSec, _ := rootConfig.GetSection(storageSectionName + "." + name)
		return nameSec
	}
	return nil
}

func getStorageForLocal(targetSec, overrideSec ConfigSection, tp targetSecType, name string) *Storage {
	storage := Storage{
		Type: StorageType(targetSec.Key("STORAGE_TYPE").String()),
	}

	targetPath := ConfigSectionKeyString(targetSec, "PATH", "")
	var fallbackPath string
	if targetPath == "" { // no path
		fallbackPath = filepath.Join(AppDataPath, name)
	} else {
		if tp == targetSecIsStorage || tp == targetSecIsDefault {
			fallbackPath = filepath.Join(targetPath, name)
		} else {
			fallbackPath = targetPath
		}
		if !filepath.IsAbs(fallbackPath) {
			fallbackPath = filepath.Join(AppDataPath, fallbackPath)
		}
	}

	if overrideSec == nil { // no override section
		storage.Path = fallbackPath
	} else {
		storage.Path = ConfigSectionKeyString(overrideSec, "PATH", "")
		if storage.Path == "" { // overrideSec has no path
			storage.Path = fallbackPath
		} else if !filepath.IsAbs(storage.Path) {
			if targetPath == "" {
				storage.Path = filepath.Join(AppDataPath, storage.Path)
			} else {
				storage.Path = filepath.Join(targetPath, storage.Path)
			}
		}
	}

	checkOverlappedPath("[storage."+name+"].PATH", storage.Path)

	return &storage
}

func getStorageForS3(targetSec, overrideSec ConfigSection, tp targetSecType, name string) *Storage {
	storage := Storage{Type: S3StorageType}
	targetSec.MapTo(&storage.S3Config)

	var defaultPath string
	if storage.S3Config.BasePath != "" {
		if tp == targetSecIsStorage || tp == targetSecIsDefault {
			defaultPath = strings.TrimSuffix(storage.S3Config.BasePath, "/") + "/" + name + "/"
		} else {
			defaultPath = storage.S3Config.BasePath
		}
	}
	if defaultPath == "" {
		defaultPath = name + "/"
	}

	if overrideSec != nil {
		storage.S3Config.ServeDirect = ConfigSectionKeyBool(overrideSec, "SERVE_DIRECT", storage.S3Config.ServeDirect)
		storage.S3Config.BasePath = ConfigSectionKeyString(overrideSec, "S3_BASE_PATH", defaultPath)
		storage.S3Config.Bucket = ConfigSectionKeyString(overrideSec, "S3_BUCKET", storage.S3Config.Bucket)
	} else {
		storage.S3Config.BasePath = defaultPath
	}
	return &storage
}

func getStorageForAzureBlob(targetSec, overrideSec ConfigSection, tp targetSecType, name string) *Storage {
	var storage Storage
	storage.Type = StorageType(targetSec.Key("STORAGE_TYPE").String())
	targetSec.MapTo(&storage.AzureBlobConfig)

	var defaultPath string
	if storage.AzureBlobConfig.BasePath != "" {
		if tp == targetSecIsStorage || tp == targetSecIsDefault {
			defaultPath = strings.TrimSuffix(storage.AzureBlobConfig.BasePath, "/") + "/" + name + "/"
		} else {
			defaultPath = storage.AzureBlobConfig.BasePath
		}
	}
	if defaultPath == "" {
		defaultPath = name + "/"
	}

	if overrideSec != nil {
		storage.AzureBlobConfig.ServeDirect = ConfigSectionKeyBool(overrideSec, "SERVE_DIRECT", storage.AzureBlobConfig.ServeDirect)
		storage.AzureBlobConfig.BasePath = ConfigSectionKeyString(overrideSec, "AZURE_BLOB_BASE_PATH", defaultPath)
		storage.AzureBlobConfig.Container = ConfigSectionKeyString(overrideSec, "AZURE_BLOB_CONTAINER", storage.AzureBlobConfig.Container)
	} else {
		storage.AzureBlobConfig.BasePath = defaultPath
	}
	return &storage
}
