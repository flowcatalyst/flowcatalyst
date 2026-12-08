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
class MailTypeResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\MailTypeResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\MailTypeResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\MailTypeResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('essential', $data) && \is_int($data['essential'])) {
            $data['essential'] = (bool) $data['essential'];
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
        }
        if (\array_key_exists('code', $data) && $data['code'] !== null) {
            $object->setCode($data['code']);
        }
        elseif (\array_key_exists('code', $data) && $data['code'] === null) {
            $object->setCode(null);
        }
        if (\array_key_exists('declaredRepeatWindowSeconds', $data) && $data['declaredRepeatWindowSeconds'] !== null) {
            $object->setDeclaredRepeatWindowSeconds($data['declaredRepeatWindowSeconds']);
        }
        elseif (\array_key_exists('declaredRepeatWindowSeconds', $data) && $data['declaredRepeatWindowSeconds'] === null) {
            $object->setDeclaredRepeatWindowSeconds(null);
        }
        if (\array_key_exists('description', $data) && $data['description'] !== null) {
            $object->setDescription($data['description']);
        }
        elseif (\array_key_exists('description', $data) && $data['description'] === null) {
            $object->setDescription(null);
        }
        if (\array_key_exists('essential', $data) && $data['essential'] !== null) {
            $object->setEssential($data['essential']);
        }
        elseif (\array_key_exists('essential', $data) && $data['essential'] === null) {
            $object->setEssential(null);
        }
        if (\array_key_exists('id', $data) && $data['id'] !== null) {
            $object->setId($data['id']);
        }
        elseif (\array_key_exists('id', $data) && $data['id'] === null) {
            $object->setId(null);
        }
        if (\array_key_exists('meterId', $data) && $data['meterId'] !== null) {
            $object->setMeterId($data['meterId']);
        }
        elseif (\array_key_exists('meterId', $data) && $data['meterId'] === null) {
            $object->setMeterId(null);
        }
        if (\array_key_exists('name', $data) && $data['name'] !== null) {
            $object->setName($data['name']);
        }
        elseif (\array_key_exists('name', $data) && $data['name'] === null) {
            $object->setName(null);
        }
        if (\array_key_exists('repeatWindowSeconds', $data) && $data['repeatWindowSeconds'] !== null) {
            $object->setRepeatWindowSeconds($data['repeatWindowSeconds']);
        }
        elseif (\array_key_exists('repeatWindowSeconds', $data) && $data['repeatWindowSeconds'] === null) {
            $object->setRepeatWindowSeconds(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['applicationCode'] = $data->getApplicationCode();
        $dataArray['code'] = $data->getCode();
        $dataArray['declaredRepeatWindowSeconds'] = $data->getDeclaredRepeatWindowSeconds();
        if ($data->isInitialized('description') && null !== $data->getDescription()) {
            $dataArray['description'] = $data->getDescription();
        }
        $dataArray['essential'] = $data->getEssential();
        $dataArray['id'] = $data->getId();
        $dataArray['meterId'] = $data->getMeterId();
        $dataArray['name'] = $data->getName();
        $dataArray['repeatWindowSeconds'] = $data->getRepeatWindowSeconds();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\MailTypeResponse::class => false];
    }
}