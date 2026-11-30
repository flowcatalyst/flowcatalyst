<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class FieldPolicyMembersNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\FieldPolicyMembers::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\FieldPolicyMembers::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\FieldPolicyMembers();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] !== null) {
            $object->setBadgeOnlyLogin($this->denormalizer->denormalize($data['badgeOnlyLogin'], \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class, 'json', $context));
        }
        elseif (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] === null) {
            $object->setBadgeOnlyLogin(null);
        }
        if (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] !== null) {
            $object->setPersonalIdleSecs($this->denormalizer->denormalize($data['personalIdleSecs'], \FlowCatalyst\Generated\Model\FieldPolicyIntMember::class, 'json', $context));
        }
        elseif (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] === null) {
            $object->setPersonalIdleSecs(null);
        }
        if (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] !== null) {
            $object->setPhotosEnabled($this->denormalizer->denormalize($data['photosEnabled'], \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class, 'json', $context));
        }
        elseif (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] === null) {
            $object->setPhotosEnabled(null);
        }
        if (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] !== null) {
            $object->setRequireEnrolledDevice($this->denormalizer->denormalize($data['requireEnrolledDevice'], \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class, 'json', $context));
        }
        elseif (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] === null) {
            $object->setRequireEnrolledDevice(null);
        }
        if (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] !== null) {
            $object->setSharedIdleSecs($this->denormalizer->denormalize($data['sharedIdleSecs'], \FlowCatalyst\Generated\Model\FieldPolicyIntMember::class, 'json', $context));
        }
        elseif (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] === null) {
            $object->setSharedIdleSecs(null);
        }
        if (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] !== null) {
            $object->setShiftMaxSecs($this->denormalizer->denormalize($data['shiftMaxSecs'], \FlowCatalyst\Generated\Model\FieldPolicyIntMember::class, 'json', $context));
        }
        elseif (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] === null) {
            $object->setShiftMaxSecs(null);
        }
        if (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] !== null) {
            $object->setUnenrolledIdleSecs($this->denormalizer->denormalize($data['unenrolledIdleSecs'], \FlowCatalyst\Generated\Model\FieldPolicyIntMember::class, 'json', $context));
        }
        elseif (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] === null) {
            $object->setUnenrolledIdleSecs(null);
        }
        if (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] !== null) {
            $object->setUnlockKeysEnabled($this->denormalizer->denormalize($data['unlockKeysEnabled'], \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class, 'json', $context));
        }
        elseif (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] === null) {
            $object->setUnlockKeysEnabled(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['badgeOnlyLogin'] = $data->getBadgeOnlyLogin() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getBadgeOnlyLogin(), 'json', $context));
        $dataArray['personalIdleSecs'] = $data->getPersonalIdleSecs() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getPersonalIdleSecs(), 'json', $context));
        $dataArray['photosEnabled'] = $data->getPhotosEnabled() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getPhotosEnabled(), 'json', $context));
        $dataArray['requireEnrolledDevice'] = $data->getRequireEnrolledDevice() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getRequireEnrolledDevice(), 'json', $context));
        $dataArray['sharedIdleSecs'] = $data->getSharedIdleSecs() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getSharedIdleSecs(), 'json', $context));
        $dataArray['shiftMaxSecs'] = $data->getShiftMaxSecs() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getShiftMaxSecs(), 'json', $context));
        $dataArray['unenrolledIdleSecs'] = $data->getUnenrolledIdleSecs() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getUnenrolledIdleSecs(), 'json', $context));
        $dataArray['unlockKeysEnabled'] = $data->getUnlockKeysEnabled() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getUnlockKeysEnabled(), 'json', $context));
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\FieldPolicyMembers::class => false];
    }
}