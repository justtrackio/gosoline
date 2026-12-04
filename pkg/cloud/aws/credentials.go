package aws

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsCfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const (
	credentialsProviderDefault     = "default"
	credentialsProviderProfile     = "profile"
	credentialsProviderAssumeRole  = "assume_role"
	credentialsProviderWebIdentity = "web_identity"
)

func GetCredentialsOption(ctx context.Context, settings ClientSettings) (func(options *awsCfg.LoadOptions) error, error) {
	if isProfileProviderSelected(settings) {
		if strings.TrimSpace(settings.Profile) == "" {
			return nil, fmt.Errorf("profile is required")
		}

		return awsCfg.WithSharedConfigProfile(settings.Profile), nil
	}

	var err error
	var credentialsProvider aws.CredentialsProvider

	if credentialsProvider, err = GetCredentialsProvider(ctx, settings); err != nil {
		return nil, fmt.Errorf("can not get credentials provider: %w", err)
	}

	if credentialsProvider == nil {
		return nil, nil
	}

	return awsCfg.WithCredentialsProvider(credentialsProvider), nil
}

func GetCredentialsProvider(ctx context.Context, settings ClientSettings) (aws.CredentialsProvider, error) {
	switch settings.CredentialsProvider {
	case "", credentialsProviderDefault:
		// Default order: profile (via GetCredentialsOption), static credentials, assume_role,
		// then the SDK credential chain or integration-test credentials.
	case credentialsProviderProfile:
		return getProfileCredentialsProvider(ctx, settings.Profile)
	case credentialsProviderWebIdentity:
		return getWebIdentityCredentialsProvider(ctx, settings)
	case credentialsProviderAssumeRole:
		if strings.TrimSpace(settings.AssumeRole) == "" {
			return nil, fmt.Errorf("credentials_provider assume_role requires assume_role")
		}

		return GetAssumeRoleCredentialsProvider(ctx, settings.AssumeRole)
	default:
		return nil, fmt.Errorf("unknown credentials_provider %q", settings.CredentialsProvider)
	}

	if settings.Credentials.AccessKeyID != "" {
		return credentials.NewStaticCredentialsProvider(settings.Credentials.AccessKeyID, settings.Credentials.SecretAccessKey, settings.Credentials.SessionToken), nil
	}

	if settings.AssumeRole != "" {
		return GetAssumeRoleCredentialsProvider(ctx, settings.AssumeRole)
	}

	return GetDefaultProvider(), nil
}

func GetAssumeRoleCredentialsProvider(ctx context.Context, roleArn string) (aws.CredentialsProvider, error) {
	var err error
	var conf aws.Config

	if conf, err = awsCfg.LoadDefaultConfig(ctx); err != nil {
		return nil, fmt.Errorf("can not load default aws config: %w", err)
	}

	stsClient := sts.NewFromConfig(conf)

	return stscreds.NewAssumeRoleProvider(stsClient, roleArn), nil
}

func getProfileCredentialsProvider(ctx context.Context, profile string) (aws.CredentialsProvider, error) {
	var err error
	var conf aws.Config

	if strings.TrimSpace(profile) == "" {
		return nil, fmt.Errorf("profile is required")
	}

	if conf, err = awsCfg.LoadDefaultConfig(ctx, awsCfg.WithSharedConfigProfile(profile)); err != nil {
		return nil, fmt.Errorf("can not load aws config for profile %q: %w", profile, err)
	}

	return conf.Credentials, nil
}

func getWebIdentityCredentialsProvider(ctx context.Context, settings ClientSettings) (aws.CredentialsProvider, error) {
	var err error
	var conf aws.Config

	roleARN := os.Getenv("AWS_ROLE_ARN")
	tokenFile := os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE")

	if strings.TrimSpace(roleARN) == "" {
		return nil, fmt.Errorf("credentials_provider web_identity requires AWS_ROLE_ARN")
	}

	if strings.TrimSpace(tokenFile) == "" {
		return nil, fmt.Errorf("credentials_provider web_identity requires AWS_WEB_IDENTITY_TOKEN_FILE")
	}

	// Web identity needs no source credentials; never resolve the default credential chain.
	if conf, err = awsCfg.LoadDefaultConfig(ctx, awsCfg.WithRegion(settings.Region), awsCfg.WithCredentialsProvider(aws.AnonymousCredentials{})); err != nil {
		return nil, fmt.Errorf("can not load web identity aws config: %w", err)
	}

	return stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(conf), roleARN, stscreds.IdentityTokenFile(tokenFile), []func(*stscreds.WebIdentityRoleOptions){
		func(options *stscreds.WebIdentityRoleOptions) {
			options.RoleSessionName = os.Getenv("AWS_ROLE_SESSION_NAME")
		},
	}...), nil
}

func isProfileProviderSelected(settings ClientSettings) bool {
	if settings.CredentialsProvider == credentialsProviderProfile {
		return true
	}

	if (settings.CredentialsProvider == "" || settings.CredentialsProvider == credentialsProviderDefault) && settings.Profile != "" {
		return true
	}

	return false
}
