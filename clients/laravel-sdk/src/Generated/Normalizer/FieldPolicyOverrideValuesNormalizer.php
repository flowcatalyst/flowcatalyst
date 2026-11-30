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
class FieldPolicyOverrideValuesNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\FieldPolicyOverrideValues::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\FieldPolicyOverrideValues::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\FieldPolicyOverrideValues();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('badgeOnlyLogin', $data) && \is_int($data['badgeOnlyLogin'])) {
            $data['badgeOnlyLogin'] = (bool) $data['badgeOnlyLogin'];
        }
        if (\array_key_exists('photosEnabled', $data) && \is_int($data['photosEnabled'])) {
            $data['photosEnabled'] = (bool) $data['photosEnabled'];
        }
        if (\array_key_exists('requireEnrolledDevice', $data) && \is_int($data['requireEnrolledDevice'])) {
            $data['requireEnrolledDevice'] = (bool) $data['requireEnrolledDevice'];
        }
        if (\array_key_exists('unlockKeysEnabled', $data) && \is_int($data['unlockKeysEnabled'])) {
            $data['unlockKeysEnabled'] = (bool) $data['unlockKeysEnabled'];
        }
        if (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] !== null) {
            $object->setBadgeOnlyLogin($data['badgeOnlyLogin']);
        }
        elseif (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] === null) {
            $object->setBadgeOnlyLogin(null);
        }
        if (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] !== null) {
            $object->setPersonalIdleSecs($data['personalIdleSecs']);
        }
        elseif (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] === null) {
            $object->setPersonalIdleSecs(null);
        }
        if (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] !== null) {
            $object->setPhotosEnabled($data['photosEnabled']);
        }
        elseif (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] === null) {
            $object->setPhotosEnabled(null);
        }
        if (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] !== null) {
            $object->setRequireEnrolledDevice($data['requireEnrolledDevice']);
        }
        elseif (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] === null) {
            $object->setRequireEnrolledDevice(null);
        }
        if (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] !== null) {
            $object->setSharedIdleSecs($data['sharedIdleSecs']);
        }
        elseif (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] === null) {
            $object->setSharedIdleSecs(null);
        }
        if (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] !== null) {
            $object->setShiftMaxSecs($data['shiftMaxSecs']);
        }
        elseif (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] === null) {
            $object->setShiftMaxSecs(null);
        }
        if (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] !== null) {
            $object->setUnenrolledIdleSecs($data['unenrolledIdleSecs']);
        }
        elseif (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] === null) {
            $object->setUnenrolledIdleSecs(null);
        }
        if (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] !== null) {
            $object->setUnlockKeysEnabled($data['unlockKeysEnabled']);
        }
        elseif (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] === null) {
            $object->setUnlockKeysEnabled(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('badgeOnlyLogin') && null !== $data->getBadgeOnlyLogin()) {
            $dataArray['badgeOnlyLogin'] = $data->getBadgeOnlyLogin();
        }
        if ($data->isInitialized('personalIdleSecs') && null !== $data->getPersonalIdleSecs()) {
            $dataArray['personalIdleSecs'] = $data->getPersonalIdleSecs();
        }
        if ($data->isInitialized('photosEnabled') && null !== $data->getPhotosEnabled()) {
            $dataArray['photosEnabled'] = $data->getPhotosEnabled();
        }
        if ($data->isInitialized('requireEnrolledDevice') && null !== $data->getRequireEnrolledDevice()) {
            $dataArray['requireEnrolledDevice'] = $data->getRequireEnrolledDevice();
        }
        if ($data->isInitialized('sharedIdleSecs') && null !== $data->getSharedIdleSecs()) {
            $dataArray['sharedIdleSecs'] = $data->getSharedIdleSecs();
        }
        if ($data->isInitialized('shiftMaxSecs') && null !== $data->getShiftMaxSecs()) {
            $dataArray['shiftMaxSecs'] = $data->getShiftMaxSecs();
        }
        if ($data->isInitialized('unenrolledIdleSecs') && null !== $data->getUnenrolledIdleSecs()) {
            $dataArray['unenrolledIdleSecs'] = $data->getUnenrolledIdleSecs();
        }
        if ($data->isInitialized('unlockKeysEnabled') && null !== $data->getUnlockKeysEnabled()) {
            $dataArray['unlockKeysEnabled'] = $data->getUnlockKeysEnabled();
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\FieldPolicyOverrideValues::class => false];
    }
}